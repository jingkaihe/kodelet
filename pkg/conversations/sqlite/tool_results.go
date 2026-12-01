package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/types/tools"
)

// Tool results are stored one row per call; conversations.tool_results is a legacy blob.

// persistedToolResult drops origin-specific view URLs without mutating the live result.
func persistedToolResult(result tools.StructuredToolResult) tools.StructuredToolResult {
	result.Attachments = slices.Clone(result.Attachments)
	for i := range result.Attachments {
		result.Attachments[i].ViewURL = ""
	}
	return result
}

// saveToolResults makes the conversation's rows match record.ToolResults,
// skipping stored results not in ChangedToolResults when it is set.
func saveToolResults(ctx context.Context, tx *sqlx.Tx, record conversations.ConversationRecord) error {
	var stored []string
	if err := tx.SelectContext(ctx, &stored,
		`SELECT tool_call_id FROM conversation_tool_results WHERE conversation_id = ?`, record.ID,
	); err != nil {
		return errors.Wrap(err, "failed to list saved tool results")
	}
	saved := make(map[string]struct{}, len(stored))
	for _, callID := range stored {
		if _, ok := record.ToolResults[callID]; ok {
			saved[callID] = struct{}{}
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM conversation_tool_results WHERE conversation_id = ? AND tool_call_id = ?`,
			record.ID, callID,
		); err != nil {
			return errors.Wrap(err, "failed to delete tool result")
		}
	}
	for callID, result := range record.ToolResults {
		if _, ok := saved[callID]; ok && record.ChangedToolResults != nil {
			if _, changed := record.ChangedToolResults[callID]; !changed {
				continue
			}
		}
		payload, err := json.Marshal(persistedToolResult(result))
		if err != nil {
			return errors.Wrapf(err, "failed to encode tool result %s", callID)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO conversation_tool_results (conversation_id, tool_call_id, result) VALUES (?, ?, ?)
			ON CONFLICT (conversation_id, tool_call_id) DO UPDATE SET result = excluded.result`,
			record.ID, callID, string(payload),
		); err != nil {
			return errors.Wrapf(err, "failed to save tool result %s", callID)
		}
	}
	return nil
}

// loadToolResults overlays rows on the legacy results; the map is never nil.
func loadToolResults(
	ctx context.Context,
	tx *sqlx.Tx,
	conversationID string,
	results map[string]tools.StructuredToolResult,
) (map[string]tools.StructuredToolResult, error) {
	if results == nil {
		results = make(map[string]tools.StructuredToolResult)
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT tool_call_id, result FROM conversation_tool_results WHERE conversation_id = ?`, conversationID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load tool results")
	}
	defer rows.Close()
	for rows.Next() {
		var callID string
		var payload sql.RawBytes
		if err := rows.Scan(&callID, &payload); err != nil {
			return nil, errors.Wrap(err, "failed to read tool result")
		}
		var result tools.StructuredToolResult
		if err := json.Unmarshal(payload, &result); err != nil {
			return nil, errors.Wrapf(err, "failed to decode tool result %s", callID)
		}
		results[callID] = result
	}
	return results, errors.Wrap(rows.Err(), "failed to load tool results")
}

// LoadToolResult loads one tool result without the rest of the conversation.
func (s *Store) LoadToolResult(ctx context.Context, conversationID, toolCallID string) (tools.StructuredToolResult, bool, error) {
	tx, err := s.db.Reader.BeginTxx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return tools.StructuredToolResult{}, false, errors.Wrap(err, "failed to begin tool result load")
	}
	defer tx.Rollback()

	var result tools.StructuredToolResult
	var payload []byte
	err = tx.QueryRowContext(ctx, `SELECT result FROM conversation_tool_results
		WHERE conversation_id = ? AND tool_call_id = ?`, conversationID, toolCallID).Scan(&payload)
	if err == nil {
		if err := json.Unmarshal(payload, &result); err != nil {
			return result, false, errors.Wrapf(err, "failed to decode tool result %s", toolCallID)
		}
		return result, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, false, errors.Wrap(err, "failed to load tool result")
	}
	var legacy JSONField[map[string]tools.StructuredToolResult]
	err = tx.GetContext(ctx, &legacy, `SELECT tool_results FROM conversations WHERE id = ?`, conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return result, false, errors.Wrapf(conversations.ErrConversationNotFound, "%s", conversationID)
	}
	if err != nil {
		return result, false, errors.Wrap(err, "failed to load legacy tool results")
	}
	result, found := legacy.Data[toolCallID]
	return result, found, nil
}
