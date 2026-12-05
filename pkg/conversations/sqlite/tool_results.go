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
	results, err := s.LoadToolResults(ctx, conversationID, []string{toolCallID})
	result, found := results[toolCallID]
	return result, found, err
}

// LoadToolResults loads the named tool results without the rest of the
// conversation; calls without a result are absent from the map. Only the
// named results are decoded, even from the legacy blob.
func (s *Store) LoadToolResults(ctx context.Context, conversationID string, toolCallIDs []string) (map[string]tools.StructuredToolResult, error) {
	results := make(map[string]tools.StructuredToolResult, len(toolCallIDs))
	if len(toolCallIDs) == 0 {
		return results, nil
	}
	tx, err := s.db.Reader.BeginTxx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, errors.Wrap(err, "failed to begin tool result load")
	}
	defer tx.Rollback()

	query, args, err := sqlx.In(`SELECT tool_call_id, result FROM conversation_tool_results
		WHERE conversation_id = ? AND tool_call_id IN (?)`, conversationID, toolCallIDs)
	if err != nil {
		return nil, errors.Wrap(err, "failed to build the tool result query")
	}
	rows, err := tx.QueryContext(ctx, query, args...)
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
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "failed to load tool results")
	}
	if len(results) == len(toolCallIDs) {
		return results, nil
	}

	var legacy JSONField[map[string]json.RawMessage]
	err = tx.GetContext(ctx, &legacy, `SELECT tool_results FROM conversations WHERE id = ?`, conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.Wrapf(conversations.ErrConversationNotFound, "%s", conversationID)
	}
	if err != nil {
		return nil, errors.Wrap(err, "failed to load legacy tool results")
	}
	for _, callID := range toolCallIDs {
		payload, ok := legacy.Data[callID]
		if _, loaded := results[callID]; loaded || !ok {
			continue
		}
		var result tools.StructuredToolResult
		if err := json.Unmarshal(payload, &result); err != nil {
			return nil, errors.Wrapf(err, "failed to decode legacy tool result %s", callID)
		}
		results[callID] = result
	}
	return results, nil
}
