package eventlog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/conversations/searchindex"
	"github.com/jingkaihe/kodelet/pkg/llm"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

// MaxEventContentBytes caps each event's stored content. Longer content
// keeps its start and end around an omission marker; content_bytes records
// the original size.
const MaxEventContentBytes = 64 * 1024

// sqliteTimeLayout matches SQLite's datetime() output, so stored UTC times
// compare correctly with expressions such as datetime('now', '-7 days').
const sqliteTimeLayout = "2006-01-02 15:04:05"

// Event is one entry of a conversation's display transcript. EntryIndex is
// the same position conversation search reports.
type Event struct {
	EntryIndex   int
	Segment      int
	Role         string
	Kind         string
	ToolName     string
	ToolCallID   string
	IsError      bool
	Content      string
	ContentBytes int
	CreatedAt    *time.Time
}

// Conversation is the event log's row for one saved conversation.
type Conversation struct {
	ID string
	// ParentID is the conversation that started this one as a subagent or
	// delegated task; empty for top-level conversations.
	ParentID     string
	Title        string
	CWD          string
	RunnerID     string
	Provider     string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	SegmentCount int
}

// Document is one conversation's projection.
type Document struct {
	Conversation Conversation
	Events       []Event
	// Source is the saved revision the projection was built from.
	Source convtypes.ConversationVersion
}

// BuildDocument projects a conversation record, including tool results, into
// events. If the transcript cannot be read, it returns the conversation row
// without events alongside the error.
func BuildDocument(record convtypes.ConversationRecord) (Document, error) {
	runnerID, _ := record.Metadata[convtypes.RunnerIDMetadataKey].(string)
	document := Document{
		Conversation: Conversation{
			ID:           record.ID,
			ParentID:     convtypes.ParentConversationIDFromMetadata(record.Metadata),
			Title:        conversations.ConversationTitle(record.Metadata, record.Summary),
			CWD:          record.CWD,
			RunnerID:     strings.TrimSpace(runnerID),
			Provider:     record.Provider,
			CreatedAt:    record.CreatedAt,
			UpdatedAt:    record.UpdatedAt,
			SegmentCount: 1,
		},
		Source: convtypes.ConversationVersion{
			ID: record.ID, UpdatedAt: record.UpdatedAt, CWD: record.CWD, RunnerID: strings.TrimSpace(runnerID),
		},
	}
	messages, err := llm.ExtractConversationRecordEntries(record)
	if err != nil {
		return document, errors.Wrap(err, "failed to extract the conversation transcript")
	}
	// Unnamed conversations are titled by their first message, as in listings.
	for _, message := range messages {
		if message.Role == "user" && message.Kind == "text" && message.ExtensionID == "" {
			document.Conversation.Title = conversations.ConversationTitle(record.Metadata, record.Summary, conversations.MessageText(message))
			break
		}
	}
	toolNames := make(map[string]string)
	segment := 0
	document.Events = make([]Event, 0, len(messages))
	for index, message := range messages {
		event := Event{
			EntryIndex: index,
			Segment:    segment,
			Role:       message.Role,
			Kind:       message.Kind,
			ToolName:   message.ToolName,
			ToolCallID: message.ToolCallID,
		}
		var content string
		switch {
		case message.Kind == "text":
			content = conversations.MessageText(message)
		case message.Kind == "thinking":
			content = message.Content
		case message.Kind == "tool-use":
			event.Kind = convtypes.EventKindToolUse
			content = searchindex.FlattenToolInput(message.Input)
			// Providers may store a display spelling of the tool name, such
			// as Anthropic subscription mode's "Bash"; the saved result
			// keeps the name Kodelet registered.
			if result, ok := record.ToolResults[message.ToolCallID]; ok && result.ToolName != "" {
				event.ToolName = result.ToolName
			}
			if message.ToolCallID != "" && event.ToolName != "" {
				toolNames[message.ToolCallID] = event.ToolName
			}
		case message.Kind == "tool-result":
			event.Kind = convtypes.EventKindToolResult
			// ToolOutput is the text the model received; Content may be the
			// structured result serialized for display.
			content = message.ToolOutput
			if strings.TrimSpace(content) == "" {
				content = message.Content
			}
			if event.ToolName == "" {
				event.ToolName = toolNames[message.ToolCallID]
			}
			if result, ok := record.ToolResults[message.ToolCallID]; ok {
				event.IsError = !result.Success
				if result.ToolName != "" {
					event.ToolName = result.ToolName
				}
				if !result.Timestamp.IsZero() {
					createdAt := result.Timestamp.UTC()
					event.CreatedAt = &createdAt
				}
			}
		case message.Kind == "context-compacted":
			event.Kind = convtypes.EventKindCompaction
			if message.Role == "" {
				event.Role = "assistant"
			}
			content = "Context compacted"
			if message.Compaction != nil {
				if summary := strings.TrimSpace(message.Compaction.Summary); summary != "" {
					content = message.Compaction.Summary
				}
				if !message.Compaction.CreatedAt.IsZero() {
					createdAt := message.Compaction.CreatedAt.UTC()
					event.CreatedAt = &createdAt
				}
			}
			// The marker closes its segment; later entries start the next.
			segment++
		case conversations.IsResourceReloadDisplayKind(message.Kind):
			event.Kind = convtypes.EventKindNotice
			content = message.Content
		default:
			content = message.Content
		}
		if event.Role == "" {
			event.Role = "system"
		}
		event.ContentBytes = len(content)
		event.Content = capContent(content, MaxEventContentBytes)
		document.Events = append(document.Events, event)
	}
	document.Conversation.SegmentCount = segment + 1
	return document, nil
}

// capContent keeps the first three quarters and the last quarter of content
// longer than limit bytes, split on UTF-8 boundaries.
func capContent(content string, limit int) string {
	if len(content) <= limit {
		return content
	}
	head := prefixUTF8(content, limit*3/4)
	tail := suffixUTF8(content, limit-len(head))
	omitted := len(content) - len(head) - len(tail)
	return head + fmt.Sprintf("\n[… %d bytes omitted …]\n", omitted) + tail
}

func prefixUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for limit > 0 && !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}

func suffixUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	start := len(value) - limit
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return value[start:]
}

// digest identifies an event's stored values, so re-indexing rewrites only
// the events that changed, usually the tail of an appended conversation.
func (e Event) digest() string {
	hash := sha256.New()
	createdAt := ""
	if e.CreatedAt != nil {
		createdAt = e.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	for _, field := range []string{
		strconv.Itoa(e.EntryIndex), strconv.Itoa(e.Segment), e.Role, e.Kind, e.ToolName, e.ToolCallID,
		strconv.FormatBool(e.IsError), strconv.Itoa(e.ContentBytes), createdAt, e.Content,
	} {
		fmt.Fprintf(hash, "%d:%s\x00", len(field), field)
	}
	return hex.EncodeToString(hash.Sum(nil)[:16])
}

func formatTime(value time.Time) string {
	return value.UTC().Format(sqliteTimeLayout)
}
