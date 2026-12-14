package base

import (
	"context"
	"reflect"
	"slices"

	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
)

// MessageHistory handles persistence for providers whose live history is a
// single message slice. Both cleanup functions must leave their input intact.
// Responses instead snapshots its input and stored items together under historyMu.
type MessageHistory[M any] struct {
	Thread       *Thread
	Messages     *[]M
	Clean        func([]M) []M
	CleanForFork func([]M) []M
	BuildRecord  func(ctx context.Context, messages []M, updateThreadMetadata bool) (convtypes.ConversationRecord, error)
}

// Save records a cleaned copy, acknowledging only the changes in a successful save.
func (h MessageHistory[M]) Save(ctx context.Context) error {
	t := h.Thread
	t.ConversationMu.Lock()
	defer t.ConversationMu.Unlock()
	if !t.Persisted || t.Store == nil {
		return nil
	}
	changes := t.PendingToolResultChanges() // before the record copies results
	record, err := h.BuildRecord(ctx, h.Clean(*h.Messages), true)
	if err != nil {
		return err
	}
	record.ChangedToolResults = changes.IDs
	if err := t.Store.Save(ctx, record); err != nil {
		return err
	}
	t.ForgetToolResultChanges(changes)
	return nil
}

// SavePending checkpoints admitted input without retaining it in the live thread.
func (h MessageHistory[M]) SavePending(ctx context.Context, provider llmtypes.Thread, message string, images ...string) error {
	return h.Thread.SavePendingUserMessage(ctx, provider, func(ctx context.Context) (context.Context, func()) {
		original := *h.Messages
		metadata := h.Thread.GetMetadata()
		*h.Messages = slices.Clone(original)
		return ctx, func() {
			*h.Messages = original
			h.Thread.RestoreMessageMetadata(metadata)
		}
	}, message, images...)
}

// SnapshotFork keeps replayable content without changing the parent thread.
func (h MessageHistory[M]) SnapshotFork(ctx context.Context) (convtypes.ConversationRecord, error) {
	t := h.Thread
	if t.ConversationForkBlocked() {
		return convtypes.ConversationRecord{}, llmtypes.ErrConversationForkUnavailable
	}
	t.ConversationMu.Lock()
	defer t.ConversationMu.Unlock()
	if !t.Persisted || t.Store == nil {
		return convtypes.ConversationRecord{}, llmtypes.ErrConversationForkUnavailable
	}
	messages := h.CleanForFork(*h.Messages)
	record, err := h.BuildRecord(ctx, messages, false)
	if err != nil {
		return convtypes.ConversationRecord{}, err
	}
	if !reflect.DeepEqual(messages, *h.Messages) {
		// The live breakdown includes content removed from the fork snapshot.
		record.Usage.ContextBreakdown = nil
	}
	return record, nil
}

// Restore validates both the persisted and cleaned display boundaries before
// replacing any live state. EnablePersistence holds ConversationMu.
func (h MessageHistory[M]) Restore(record convtypes.ConversationRecord, messages []M, provider string) error {
	if err := record.CompactionHistory.Validate(record.RawMessages); err != nil {
		return errors.Wrapf(err, "invalid %s compaction history", provider)
	}
	messages = h.Clean(messages)
	if history := record.CompactionHistory; history != nil && history.ActiveDisplayStart > len(messages) {
		return errors.Errorf("invalid compaction display boundary %d for %d items after %s cleanup",
			history.ActiveDisplayStart, len(messages), provider)
	}
	*h.Messages = messages
	h.Thread.SetCompactionHistory(record.CompactionHistory)
	h.Thread.Usage = &record.Usage
	h.Thread.SetMetadata(record.Metadata)
	h.Thread.ResetStructuredToolResults(record.ToolResults)
	return nil
}
