package sqlite

import (
	"context"
	"database/sql"
	"strings"

	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/types/conversations"
)

const (
	searchSnippetTokens   = 32
	searchSnippetEllipsis = "…"
	searchHighlight       = "**"
)

// searchMatchesRankedHook runs between ranking matches and loading their
// snippets. Tests use it to write concurrently; it is always nil otherwise.
var searchMatchesRankedHook func()

// searchScoreSQL weights FTS5 bm25 ranks by entry kind. Ranks are negative and
// lower is better, so a factor below one demotes tool inputs relative to prose.
const searchScoreSQL = `m.rank * CASE e.kind WHEN 'tool-use' THEN 0.5 ELSE 1.0 END`

// Materialize MATCH before joins/aggregates so FTS5 rank functions remain valid.
// Compute bm25 only for relevance sorting to avoid slowing filter queries.
func searchHitsCTE(ranked bool) string {
	rank, score := "", ""
	if ranked {
		rank = ", rank"
		score = ", MIN(" + searchScoreSQL + ") AS search_score"
	}
	return `WITH search_matches AS MATERIALIZED (
	SELECT rowid AS entry_id` + rank + ` FROM conversation_search WHERE conversation_search MATCH :search_match
), search_hits AS (
	SELECT e.conversation_id` + score + `, COUNT(*) AS search_match_count
	FROM search_matches m
	JOIN conversation_search_entries e ON e.id = m.entry_id
	GROUP BY e.conversation_id
)
`
}

// PendingSearchIndex returns conversations whose search entries are missing,
// stale, or built by another extraction version, most recently updated first.
// Dirtiness is derived from the database, so saves by any process are found.
func (s *Store) PendingSearchIndex(ctx context.Context, version int) ([]conversations.SearchIndexCandidate, error) {
	var candidates []conversations.SearchIndexCandidate
	err := s.db.Reader.SelectContext(ctx, &candidates, `
		SELECT s.id, s.updated_at
		FROM conversation_summaries s
		LEFT JOIN conversation_search_state st ON st.conversation_id = s.id
		WHERE st.conversation_id IS NULL
			OR st.index_version <> ?
			OR st.source_updated_at IS NOT s.updated_at
		ORDER BY s.updated_at DESC
	`, version)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list conversations pending search indexing")
	}
	return candidates, nil
}

// ConversationVersions lists every saved conversation's ID, update time,
// directory and runner, for indexes kept outside this database such as the
// conversation event log.
func (s *Store) ConversationVersions(ctx context.Context) ([]conversations.ConversationVersion, error) {
	var versions []conversations.ConversationVersion
	err := s.db.Reader.SelectContext(ctx, &versions, `
		SELECT id, updated_at, COALESCE(cwd, '') AS cwd,
			COALESCE(CASE WHEN json_valid(metadata) THEN CAST(json_extract(metadata, '$.runner_id') AS TEXT) END, '') AS runner_id
		FROM conversation_summaries`)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list conversation versions")
	}
	return versions, nil
}

// LoadSearchSource loads the fields needed to build search entries, skipping
// usage and structured tool results, which dominate stored conversation size.
func (s *Store) LoadSearchSource(ctx context.Context, id string) (conversations.ConversationRecord, error) {
	tx, err := s.db.Reader.BeginTxx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return conversations.ConversationRecord{}, errors.Wrap(err, "failed to begin search source load")
	}
	defer tx.Rollback()
	var dbRecord dbConversationRecord
	err = tx.GetContext(ctx, &dbRecord, `
		SELECT id, cwd, raw_messages, provider, summary, created_at, updated_at, metadata, compaction_history
		FROM conversations WHERE id = ?
	`, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return conversations.ConversationRecord{}, errors.Wrapf(conversations.ErrConversationNotFound, "%s", id)
		}
		return conversations.ConversationRecord{}, errors.Wrap(err, "failed to load conversation for search indexing")
	}
	record := dbRecord.ToConversationRecord()
	if err := loadMessages(ctx, tx, &record); err != nil {
		return conversations.ConversationRecord{}, err
	}
	return record, nil
}

// ReplaceSearchIndex atomically replaces one conversation's search entries.
// It reports false without writing when the conversation changed after the
// document was extracted, leaving it pending for the next pass. Unchanged
// content only advances the recorded source version.
func (s *Store) ReplaceSearchIndex(ctx context.Context, document conversations.SearchDocument) (bool, error) {
	// Writer transactions begin IMMEDIATE, reserving the write lock before
	// reading, so a concurrent save cannot make this snapshot unwritable.
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return false, errors.Wrap(err, "failed to begin search index transaction")
	}
	defer tx.Rollback()

	var updatedAt sql.NullTime
	err = tx.GetContext(ctx, &updatedAt, `SELECT updated_at FROM conversation_summaries WHERE id = ?`, document.ConversationID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := deleteSearchIndex(ctx, tx, document.ConversationID); err != nil {
			return false, err
		}
		return false, errors.Wrap(tx.Commit(), "failed to commit search index removal")
	case err != nil:
		return false, errors.Wrap(err, "failed to check conversation for search indexing")
	case !updatedAt.Valid || !updatedAt.Time.Equal(document.SourceUpdatedAt):
		return false, nil
	}

	var state struct {
		Version     int    `db:"index_version"`
		ContentHash string `db:"content_hash"`
	}
	err = tx.GetContext(ctx, &state, `
		SELECT index_version, content_hash FROM conversation_search_state WHERE conversation_id = ?
	`, document.ConversationID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, errors.Wrap(err, "failed to load search index state")
	}
	unchanged := err == nil && state.Version == document.Version && state.ContentHash == document.ContentHash
	if !unchanged {
		if err := deleteSearchIndex(ctx, tx, document.ConversationID); err != nil {
			return false, err
		}
		if err := insertSearchEntries(ctx, tx, document); err != nil {
			return false, err
		}
	}
	// Copy updated_at through SQL so the stored value compares exactly with
	// conversation_summaries.updated_at in PendingSearchIndex.
	_, err = tx.ExecContext(ctx, `
		INSERT INTO conversation_search_state (conversation_id, source_updated_at, index_version, content_hash)
		SELECT id, updated_at, ?, ? FROM conversation_summaries WHERE id = ?
		ON CONFLICT(conversation_id) DO UPDATE SET
			source_updated_at = excluded.source_updated_at,
			index_version = excluded.index_version,
			content_hash = excluded.content_hash
	`, document.Version, document.ContentHash, document.ConversationID)
	if err != nil {
		return false, errors.Wrap(err, "failed to save search index state")
	}
	if err := tx.Commit(); err != nil {
		return false, errors.Wrap(err, "failed to commit search index")
	}
	return true, nil
}

// PruneSearchIndex removes search entries of conversations deleted without
// going through Store.Delete, such as by another process or an older binary.
func (s *Store) PruneSearchIndex(ctx context.Context) (int, error) {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return 0, errors.Wrap(err, "failed to begin search index pruning")
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		DELETE FROM conversation_search_entries WHERE conversation_id IN (
			SELECT st.conversation_id FROM conversation_search_state st
			WHERE NOT EXISTS (SELECT 1 FROM conversation_summaries s WHERE s.id = st.conversation_id)
		)
	`)
	if err != nil {
		return 0, errors.Wrap(err, "failed to prune search entries")
	}
	result, err := tx.ExecContext(ctx, `
		DELETE FROM conversation_search_state
		WHERE NOT EXISTS (SELECT 1 FROM conversation_summaries s WHERE s.id = conversation_search_state.conversation_id)
	`)
	if err != nil {
		return 0, errors.Wrap(err, "failed to prune search index state")
	}
	pruned, err := result.RowsAffected()
	if err != nil {
		return 0, errors.Wrap(err, "failed to count pruned search index state")
	}
	if err := tx.Commit(); err != nil {
		return 0, errors.Wrap(err, "failed to commit search index pruning")
	}
	return int(pruned), nil
}

func deleteSearchIndex(ctx context.Context, execer sqlx.ExecerContext, conversationID string) error {
	if _, err := execer.ExecContext(ctx, `DELETE FROM conversation_search_entries WHERE conversation_id = ?`, conversationID); err != nil {
		return errors.Wrap(err, "failed to delete search entries")
	}
	if _, err := execer.ExecContext(ctx, `DELETE FROM conversation_search_state WHERE conversation_id = ?`, conversationID); err != nil {
		return errors.Wrap(err, "failed to delete search index state")
	}
	return nil
}

func insertSearchEntries(ctx context.Context, tx *sqlx.Tx, document conversations.SearchDocument) error {
	if len(document.Entries) == 0 {
		return nil
	}
	statement, err := tx.PreparexContext(ctx, `
		INSERT INTO conversation_search_entries (conversation_id, entry_index, role, kind, payload)
		VALUES (?, ?, ?, ?, ?)
	`)
	if err != nil {
		return errors.Wrap(err, "failed to prepare search entry insert")
	}
	defer statement.Close()
	for _, entry := range document.Entries {
		_, err := statement.ExecContext(ctx, document.ConversationID, entry.EntryIndex, entry.Role, entry.Kind, entry.Payload)
		if err != nil {
			return errors.Wrap(err, "failed to insert search entry")
		}
	}
	return nil
}

// The unary + keeps rowid filters out of the FTS5 plan, avoiding a full MATCH
// re-evaluation per row. Compute ranks for page entries and snippets only for
// selected rows. The caller must use one read transaction: a concurrent re-index
// between ranking and snippet queries can delete/reuse the ranked row IDs.
func loadSearchMatches(ctx context.Context, queryer sqlx.QueryerContext, match string, conversationIDs []string, perConversation int) (map[string][]conversations.SearchMatch, error) {
	matches := make(map[string][]conversations.SearchMatch, len(conversationIDs))
	if len(conversationIDs) == 0 || perConversation <= 0 {
		return matches, nil
	}
	query, args, err := sqlx.In(`
		WITH search_matches AS MATERIALIZED (
			SELECT rowid AS entry_id, rank FROM conversation_search
			WHERE conversation_search MATCH ?
				AND +rowid IN (SELECT id FROM conversation_search_entries WHERE conversation_id IN (?))
		), ranked AS (
			SELECT e.id, e.conversation_id, e.entry_index, e.role, e.kind,
				ROW_NUMBER() OVER (
					PARTITION BY e.conversation_id
					ORDER BY `+searchScoreSQL+`, e.entry_index
				) AS position
			FROM search_matches m
			JOIN conversation_search_entries e ON e.id = m.entry_id
		)
		SELECT id, conversation_id, entry_index, role, kind
		FROM ranked
		WHERE position <= ?
		ORDER BY conversation_id, position
	`, match, conversationIDs, perConversation)
	if err != nil {
		return nil, errors.Wrap(err, "failed to build search match query")
	}
	var rows []struct {
		ID             int64  `db:"id"`
		ConversationID string `db:"conversation_id"`
		EntryIndex     int    `db:"entry_index"`
		Role           string `db:"role"`
		Kind           string `db:"kind"`
	}
	if err := sqlx.SelectContext(ctx, queryer, &rows, query, args...); err != nil {
		return nil, errors.Wrap(err, "failed to rank search matches")
	}
	if len(rows) == 0 {
		return matches, nil
	}
	if searchMatchesRankedHook != nil {
		searchMatchesRankedHook()
	}

	entryIDs := make([]int64, len(rows))
	for index, row := range rows {
		entryIDs[index] = row.ID
	}
	query, args, err = sqlx.In(`
		SELECT rowid AS id, snippet(conversation_search, 0, ?, ?, ?, ?) AS snippet
		FROM conversation_search
		WHERE conversation_search MATCH ? AND +rowid IN (?)
	`, searchHighlight, searchHighlight, searchSnippetEllipsis, searchSnippetTokens, match, entryIDs)
	if err != nil {
		return nil, errors.Wrap(err, "failed to build search snippet query")
	}
	var snippets []struct {
		ID      int64  `db:"id"`
		Snippet string `db:"snippet"`
	}
	if err := sqlx.SelectContext(ctx, queryer, &snippets, query, args...); err != nil {
		return nil, errors.Wrap(err, "failed to load search snippets")
	}
	snippetByID := make(map[int64]string, len(snippets))
	for _, snippet := range snippets {
		snippetByID[snippet.ID] = strings.Join(strings.Fields(snippet.Snippet), " ")
	}
	for _, row := range rows {
		matches[row.ConversationID] = append(matches[row.ConversationID], conversations.SearchMatch{
			EntryIndex: row.EntryIndex,
			Role:       row.Role,
			Kind:       row.Kind,
			Snippet:    snippetByID[row.ID],
		})
	}
	return matches, nil
}
