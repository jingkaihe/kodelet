package eventlog

import (
	"context"
	"database/sql"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/db"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

// maxConcurrentQueries bounds agent queries so they cannot occupy every
// reader connection the indexer needs.
const maxConcurrentQueries = 2

// Store reads and writes the event log database. It never opens or closes
// the database; the process that opened it owns its lifetime.
type Store struct {
	db           *db.DB
	queries      chan struct{}
	queryTimeout time.Duration
}

// IndexState is the saved conversation revision a projection was built from.
type IndexState struct {
	// Source is the saved revision the projection was built from.
	Source            convtypes.ConversationVersion
	ProjectionVersion int
}

type indexStateRow struct {
	ConversationID    string `db:"conversation_id"`
	SourceUpdatedAt   string `db:"source_updated_at"`
	SourceCWD         string `db:"source_cwd"`
	SourceRunnerID    string `db:"source_runner_id"`
	ProjectionVersion int    `db:"projection_version"`
}

const selectIndexState = `SELECT conversation_id, source_updated_at, source_cwd, source_runner_id, projection_version FROM index_state`

func (row indexStateRow) state() IndexState {
	updatedAt, err := time.Parse(time.RFC3339Nano, row.SourceUpdatedAt)
	if err != nil {
		// An unreadable state is stale; re-indexing replaces it.
		updatedAt = time.Time{}
	}
	return IndexState{
		Source: convtypes.ConversationVersion{
			ID: row.ConversationID, UpdatedAt: updatedAt, CWD: row.SourceCWD, RunnerID: row.SourceRunnerID,
		},
		ProjectionVersion: row.ProjectionVersion,
	}
}

// NewStore creates or upgrades the event log schema in database, which must
// be dedicated to the event log.
func NewStore(ctx context.Context, database *db.DB) (*Store, error) {
	if database == nil {
		return nil, errors.New("event log database is required")
	}
	if err := ensureSchema(ctx, database); err != nil {
		return nil, err
	}
	return &Store{
		db:           database,
		queries:      make(chan struct{}, maxConcurrentQueries),
		queryTimeout: QueryTimeout,
	}, nil
}

// States returns the indexed revision of every projected conversation.
func (s *Store) States(ctx context.Context) (map[string]IndexState, error) {
	var rows []indexStateRow
	if err := s.db.Reader.SelectContext(ctx, &rows, selectIndexState); err != nil {
		return nil, errors.Wrap(err, "failed to read event log index state")
	}
	states := make(map[string]IndexState, len(rows))
	for _, row := range rows {
		states[row.ConversationID] = row.state()
	}
	return states, nil
}

// State returns one conversation's indexed revision.
func (s *Store) State(ctx context.Context, conversationID string) (IndexState, bool, error) {
	var row indexStateRow
	err := s.db.Reader.GetContext(ctx, &row, selectIndexState+` WHERE conversation_id = ?`, conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return IndexState{}, false, nil
	}
	if err != nil {
		return IndexState{}, false, errors.Wrap(err, "failed to read event log index state")
	}
	return row.state(), true, nil
}

// current reports whether the state was built from version by the current
// extraction rules.
func (state IndexState) current(version convtypes.ConversationVersion) bool {
	return state.ProjectionVersion == ProjectionVersion && state.Source.UpdatedAt.Equal(version.UpdatedAt) &&
		state.Source.CWD == version.CWD && state.Source.RunnerID == version.RunnerID
}

// Replace stores a conversation's projection. Events whose digests are
// unchanged are kept, so appending to a conversation inserts only new events.
func (s *Store) Replace(ctx context.Context, document Document) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin event log update")
	}
	defer tx.Rollback()
	if err := replace(ctx, tx, document); err != nil {
		return err
	}
	return errors.Wrap(tx.Commit(), "failed to commit the event log update")
}

func replace(ctx context.Context, tx *sqlx.Tx, document Document) error {
	conversationID := document.Conversation.ID
	var existing []string
	err := tx.SelectContext(ctx, &existing, `SELECT digest FROM events WHERE conversation_id = ? ORDER BY entry_index`, conversationID)
	if err != nil {
		return errors.Wrap(err, "failed to read indexed events")
	}
	digests := make([]string, len(document.Events))
	unchanged := 0
	for i, event := range document.Events {
		digests[i] = event.digest()
		if unchanged == i && i < len(existing) && existing[i] == digests[i] {
			unchanged++
		}
	}
	if unchanged < len(existing) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE conversation_id = ? AND entry_index >= ?`, conversationID, unchanged); err != nil {
			return errors.Wrap(err, "failed to delete changed events")
		}
	}
	inserted := unchanged < len(document.Events)
	if inserted {
		if err := insertEvents(ctx, tx, conversationID, document.Events[unchanged:], digests[unchanged:]); err != nil {
			return err
		}
	}

	conversation := document.Conversation
	_, err = tx.ExecContext(ctx, `
		INSERT INTO conversations (id, parent_id, title, cwd, runner_id, provider, created_at, updated_at, event_count, segment_count)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			parent_id = excluded.parent_id, title = excluded.title, cwd = excluded.cwd, runner_id = excluded.runner_id,
			provider = excluded.provider, created_at = excluded.created_at, updated_at = excluded.updated_at,
			event_count = excluded.event_count, segment_count = excluded.segment_count
	`,
		conversation.ID, nullable(conversation.ParentID), conversation.Title, nullable(conversation.CWD), nullable(conversation.RunnerID),
		nullable(conversation.Provider), formatTime(conversation.CreatedAt), formatTime(conversation.UpdatedAt),
		len(document.Events), conversation.SegmentCount,
	)
	if err != nil {
		return errors.Wrap(err, "failed to store the conversation row")
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO index_state (conversation_id, source_updated_at, source_cwd, source_runner_id, projection_version)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(conversation_id) DO UPDATE SET
			source_updated_at = excluded.source_updated_at, source_cwd = excluded.source_cwd,
			source_runner_id = excluded.source_runner_id, projection_version = excluded.projection_version
	`, conversationID, document.Source.UpdatedAt.UTC().Format(time.RFC3339Nano), document.Source.CWD, document.Source.RunnerID,
		ProjectionVersion)
	if err != nil {
		return errors.Wrap(err, "failed to store event log index state")
	}
	// Index the inserted events with one statement, last, so FTS5 keeps
	// their terms in memory and writes them as one segment on commit.
	if inserted {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO events_fts(rowid, content)
			SELECT id, content FROM events WHERE conversation_id = ? AND entry_index >= ?
		`, conversationID, unchanged)
		if err != nil {
			return errors.Wrap(err, "failed to index the inserted events for full-text search")
		}
	}
	return nil
}

func insertEvents(ctx context.Context, tx *sqlx.Tx, conversationID string, events []Event, digests []string) error {
	statement, err := tx.PrepareContext(ctx, `
		INSERT INTO events (
			conversation_id, entry_index, segment, role, kind, tool_name, tool_call_id,
			is_error, content, content_bytes, created_at, digest
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return errors.Wrap(err, "failed to prepare event insert")
	}
	defer statement.Close()
	for i, event := range events {
		var createdAt any
		if event.CreatedAt != nil {
			createdAt = formatTime(*event.CreatedAt)
		}
		_, err := statement.ExecContext(ctx,
			conversationID, event.EntryIndex, event.Segment, event.Role, event.Kind,
			nullable(event.ToolName), nullable(event.ToolCallID), event.IsError,
			event.Content, event.ContentBytes, createdAt, digests[i],
		)
		if err != nil {
			return errors.Wrapf(err, "failed to insert event %d", event.EntryIndex)
		}
	}
	return nil
}

// Delete removes the projections of conversations that no longer exist.
func (s *Store) Delete(ctx context.Context, conversationIDs []string) error {
	if len(conversationIDs) == 0 {
		return nil
	}
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin event log pruning")
	}
	defer tx.Rollback()
	for _, id := range conversationIDs {
		for _, statement := range []string{
			`DELETE FROM events WHERE conversation_id = ?`,
			`DELETE FROM conversations WHERE id = ?`,
			`DELETE FROM index_state WHERE conversation_id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, statement, id); err != nil {
				return errors.Wrapf(err, "failed to prune conversation %s from the event log", id)
			}
		}
	}
	return errors.Wrap(tx.Commit(), "failed to commit event log pruning")
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}
