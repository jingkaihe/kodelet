package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/types/tools"
)

// toolResultSummary is the part of a structured tool result the conversation
// event log projects. Decoding only these fields skips each result's data and
// metadata, which dominate stored conversation size.
type toolResultSummary struct {
	ToolName  string    `json:"toolName"`
	Success   bool      `json:"success"`
	Timestamp time.Time `json:"timestamp"`
}

func (s toolResultSummary) result() tools.StructuredToolResult {
	return tools.StructuredToolResult{ToolName: s.ToolName, Success: s.Success, Timestamp: s.Timestamp}
}

// dbEventSourceRecord reads the legacy tool results blob as summaries.
type dbEventSourceRecord struct {
	dbConversationRecord
	ToolResultSummaries JSONField[map[string]toolResultSummary] `db:"tool_result_summaries"`
}

// LoadEventSource loads what the conversation event log projects: the
// transcript, metadata and runner, without usage. Tool results hold only
// their tool name, success and timestamp; LoadToolResult reads a whole one.
func (s *Store) LoadEventSource(ctx context.Context, id string) (conversations.ConversationRecord, error) {
	tx, err := s.db.Reader.BeginTxx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return conversations.ConversationRecord{}, errors.Wrap(err, "failed to begin event source load")
	}
	defer tx.Rollback()

	var dbRecord dbEventSourceRecord
	err = tx.GetContext(ctx, &dbRecord, `
		SELECT id, cwd, raw_messages, provider, summary, created_at, updated_at, metadata, compaction_history,
			tool_results AS tool_result_summaries
		FROM conversations WHERE id = ?
	`, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return conversations.ConversationRecord{}, errors.Wrapf(conversations.ErrConversationNotFound, "%s", id)
		}
		return conversations.ConversationRecord{}, errors.Wrap(err, "failed to load conversation for the event log")
	}
	record := dbRecord.ToConversationRecord()
	if err := loadMessages(ctx, tx, &record); err != nil {
		return conversations.ConversationRecord{}, err
	}
	record.ToolResults = make(map[string]tools.StructuredToolResult, len(dbRecord.ToolResultSummaries.Data))
	for callID, summary := range dbRecord.ToolResultSummaries.Data {
		record.ToolResults[callID] = summary.result()
	}
	if err := loadToolResultSummaries(ctx, tx, id, record.ToolResults); err != nil {
		return conversations.ConversationRecord{}, err
	}
	if err := loadRunnerAffinity(ctx, tx, &record); err != nil {
		return conversations.ConversationRecord{}, err
	}
	return record, nil
}

// loadToolResultSummaries overlays summaries of the result rows on results.
func loadToolResultSummaries(ctx context.Context, tx *sqlx.Tx, conversationID string, results map[string]tools.StructuredToolResult) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT tool_call_id, result FROM conversation_tool_results WHERE conversation_id = ?`, conversationID)
	if err != nil {
		return errors.Wrap(err, "failed to load tool results")
	}
	defer rows.Close()
	for rows.Next() {
		var callID string
		var payload sql.RawBytes
		if err := rows.Scan(&callID, &payload); err != nil {
			return errors.Wrap(err, "failed to read tool result")
		}
		var summary toolResultSummary
		if err := json.Unmarshal(payload, &summary); err != nil {
			return errors.Wrapf(err, "failed to decode tool result %s", callID)
		}
		results[callID] = summary.result()
	}
	return errors.Wrap(rows.Err(), "failed to load tool results")
}

// loadRunnerAffinity records the conversation's runner binding, if any, in
// its metadata.
func loadRunnerAffinity(ctx context.Context, tx *sqlx.Tx, record *conversations.ConversationRecord) error {
	var affinity struct {
		RunnerID           string `db:"runner_id"`
		EnvironmentProfile string `db:"environment_profile"`
	}
	err := tx.GetContext(ctx, &affinity, `
		SELECT runner_id, environment_profile
		FROM conversation_runner_affinity
		WHERE conversation_id = ?
	`, record.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return errors.Wrap(err, "failed to load conversation runner affinity")
	}
	if record.Metadata == nil {
		record.Metadata = make(map[string]any)
	}
	record.Metadata[conversations.RunnerIDMetadataKey] = affinity.RunnerID
	record.Metadata[conversations.RunnerEnvironmentProfileMetadataKey] = affinity.EnvironmentProfile
	return nil
}
