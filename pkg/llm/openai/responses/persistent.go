package responses

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/sysprompt"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/openai/openai-go/v4/responses"
	"github.com/pkg/errors"
)

const persistentTurnBudget = 24 * time.Hour

var errPersistentDeadline = errors.Wrap(context.DeadlineExceeded, "persistent reasoning reached its 24-hour deadline")

// A weak-model or compaction request may share the main run's environment.
func withoutClockTools(definitions []responses.ToolUnionParam) []responses.ToolUnionParam {
	return slices.DeleteFunc(definitions, func(tool responses.ToolUnionParam) bool {
		f := tool.OfFunction
		return f != nil && (f.Name == tools.ClockNowToolName || f.Name == tools.ClockSleepToolName)
	})
}

// Only the timer is ephemeral. The standing instructions, per-turn budget and
// clock reminders are ordinary developer items in the active inference window.
type persistentTurn struct {
	deadline     time.Time
	lastReminder time.Time
}

const (
	persistentModeTag = "<persistent_mode>"
	turnBudgetTag     = "<persistent_turn_budget>"
	timeReminderTag   = "<current_time_reminder>"
	persistentModeOff = persistentModeTag + "The previously provided persistent-mode instructions no longer apply.</persistent_mode>"
	turnBudgetOff     = turnBudgetTag + "The previous reasoning budget and deadline no longer apply.</persistent_turn_budget>"
)

// Derive the baseline from the retained window, not the selected effort. This
// also works after resume, fork, compaction, or loading a pre-feature history.
func (t *Thread) activePersistentInstructions() string {
	t.historyMu.Lock()
	defer t.historyMu.Unlock()
	for i := len(t.storedItems) - 1; i >= 0; i-- {
		item := &t.storedItems[i]
		if item.Role != "developer" || item.Type != "message" || !strings.HasPrefix(item.Content, persistentModeTag) {
			continue
		}
		if item.Content == persistentModeOff {
			return ""
		}
		return item.Content
	}
	return ""
}

// Plain-text developer messages need no duplicate raw SDK payload. Commit
// related changes together so a live fork cannot see half a transition.
func (t *Thread) appendDeveloperMessages(ctx context.Context, texts ...string) {
	items := make([]StoredInputItem, len(texts))
	for i, text := range texts {
		items[i] = StoredInputItem{Type: "message", Role: "developer", Content: text}
	}
	t.appendHistoryItemsFromContext(ctx, fromStoredItems(items), items)
}

// Append changes before the incoming user message. Never replace an earlier
// item: even a deactivation must leave the previous request prefix intact.
func (t *Thread) recordPersistentContext(ctx context.Context) {
	previous := t.activePersistentInstructions()
	turn := t.persistentTurn
	if turn == nil {
		if previous != "" {
			t.appendDeveloperMessages(ctx, persistentModeOff, turnBudgetOff)
		}
		return
	}
	// Every new turn gets a budget, even for starts in the same UTC second.
	// A replacement window within the turn reuses the original deadline.
	budget := turnBudgetTag + "This replaces any previous task deadline. Task deadline: " +
		turn.deadline.UTC().Format(time.RFC3339) + "</persistent_turn_budget>"
	if previous != sysprompt.PersistentInstructions {
		t.appendDeveloperMessages(ctx, sysprompt.PersistentInstructions, budget)
	} else {
		t.appendDeveloperMessages(ctx, budget)
	}
	turn.lastReminder = time.Time{}
}

// Record once per exchange, after any steering and before transport retries.
func (t *Thread) recordTimeReminder(ctx context.Context, now time.Time) {
	turn := t.persistentTurn
	if now.Sub(turn.lastReminder) < time.Minute {
		return
	}
	text := timeReminderTag + "Current time: " + now.UTC().Format(time.RFC3339) + "</current_time_reminder>"
	t.appendDeveloperMessages(ctx, text)
	turn.lastReminder = now
}

// Only filter a private request snapshot. Weak models and utility prompts must
// not act on standing instructions from the main thread.
func withoutPersistentContext(items []responses.ResponseInputItemUnionParam) []responses.ResponseInputItemUnionParam {
	return slices.DeleteFunc(items, func(item responses.ResponseInputItemUnionParam) bool {
		msg := item.OfMessage
		if msg == nil || msg.Role != responses.EasyInputMessageRoleDeveloper {
			return false
		}
		text := msg.Content.OfString.Value
		return strings.HasPrefix(text, persistentModeTag) || strings.HasPrefix(text, turnBudgetTag) || strings.HasPrefix(text, timeReminderTag)
	})
}
