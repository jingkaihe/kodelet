// Package sqlite provides SQLite-specific implementation for conversation storage.
// It implements the ConversationStore interface using SQLite database with
// optimized WAL mode configuration, schema migrations, and efficient querying.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/artifacts"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/types/conversations"
)

// projectOf selects the project of a row in conversation_summaries.
const projectOf = `(SELECT project_id FROM conversation_projects WHERE conversation_id = conversation_summaries.id)`

// Store implements ConversationStore using SQLite database
type Store struct {
	db *db.DB
}

// NewStore returns a conversation store backed by database, which the caller
// owns and closes after the store. Migrations must have been applied.
func NewStore(database *db.DB) *Store {
	return &Store{db: database}
}

// Save persists a conversation record to the database using UPSERT to preserve created_at timestamps
func (s *Store) Save(ctx context.Context, record conversations.ConversationRecord) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin transaction")
	}
	defer tx.Rollback()
	if err := saveConversationRecord(ctx, tx, record); err != nil {
		return err
	}
	if admission, ok := conversations.TurnAdmissionFromContext(ctx); ok {
		if admission.ConversationID != record.ID || admission.RunID == "" || admission.RunnerID == "" {
			return errors.New("conversation checkpoint does not match its admission")
		}
		now := time.Now().UTC()
		result, err := tx.ExecContext(ctx, `INSERT INTO conversation_runner_affinity
			(conversation_id, runner_id, environment_profile, created_at, updated_at)
			SELECT ?, ?, ?, ?, ? WHERE EXISTS (
				SELECT 1 FROM chat_turns ct JOIN runner_runs rr ON rr.id = ct.run_id
				WHERE ct.conversation_id = ? AND ct.run_id = ? AND ct.status = 'running'
				AND NOT ct.cancel_requested AND rr.conversation_id = ct.conversation_id
				AND rr.runner_id = ? AND rr.status = 'opening'
			) ON CONFLICT(conversation_id) DO UPDATE SET updated_at = excluded.updated_at
			WHERE conversation_runner_affinity.runner_id = excluded.runner_id
			AND conversation_runner_affinity.environment_profile = excluded.environment_profile`,
			admission.ConversationID, admission.RunnerID, admission.EnvironmentProfile, now, now,
			admission.ConversationID, admission.RunID, admission.RunnerID)
		if err != nil {
			return errors.Wrap(err, "failed to checkpoint conversation affinity")
		}
		count, err := result.RowsAffected()
		if err != nil || count != 1 {
			return errors.New("conversation checkpoint admission was cancelled, changed or is unavailable")
		}
	}
	return tx.Commit()
}

// SaveConversationFork atomically saves a fork and copies the source's runner affinity and project.
func (s *Store) SaveConversationFork(ctx context.Context, sourceConversationID string, forked conversations.ConversationRecord) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin transaction")
	}
	defer tx.Rollback()

	if err := saveConversationRecord(ctx, tx, forked); err != nil {
		return err
	}

	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO conversation_runner_affinity (
			conversation_id, runner_id, environment_profile, created_at, updated_at
		)
		SELECT ?, runner_id, environment_profile, ?, ?
		FROM conversation_runner_affinity
		WHERE conversation_id = ?
	`, forked.ID, now, now, strings.TrimSpace(sourceConversationID))
	if err != nil {
		return errors.Wrap(err, "failed to copy conversation runner affinity")
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO conversation_projects (conversation_id, project_id, created_at)
		SELECT ?, project_id, ? FROM conversation_projects WHERE conversation_id = ?
	`, forked.ID, now, strings.TrimSpace(sourceConversationID))
	if err != nil {
		return errors.Wrap(err, "failed to copy the conversation's project")
	}

	return tx.Commit()
}

func saveConversationRecord(ctx context.Context, tx *sqlx.Tx, record conversations.ConversationRecord) error {
	if err := record.CompactionHistory.Validate(record.RawMessages); err != nil {
		return err
	}
	if _, err := conversations.SessionFromMetadata(record.Metadata); err != nil {
		return err
	}
	// Ensure UpdatedAt is set to current time for saves
	record.UpdatedAt = time.Now()

	// Convert to database models
	dbRecord := fromConversationRecord(record)
	dbSummary := fromConversationSummary(record.ToSummary())
	asRows := storesMessagesAsRows(record)
	if asRows {
		// Messages are saved as rows; the conversation keeps only the archive markers.
		dbRecord.RawMessages = json.RawMessage(`[]`)
		dbRecord.CompactionHistory.Data = archiveMarkers(record.CompactionHistory)
	}

	// Insert or update conversation record with UPSERT to preserve created_at.
	// Tool results are saved as rows below, so the legacy blob is cleared.
	// Compare the deterministically encoded session inside the write, too: a
	// stale checkpoint cannot add, replace or discard another creator's policy.
	conversationQuery := `
		INSERT INTO conversations (
			id, cwd, raw_messages, provider, usage,
			summary, created_at, updated_at, metadata, compaction_history
		) VALUES (
			:id, :cwd, :raw_messages, :provider, :usage,
			:summary, :created_at, :updated_at, :metadata, :compaction_history
		)
		ON CONFLICT(id) DO UPDATE SET
			cwd = excluded.cwd,
			raw_messages = excluded.raw_messages,
			provider = excluded.provider,
			usage = excluded.usage,
			summary = excluded.summary,
			updated_at = excluded.updated_at,
			metadata = excluded.metadata,
			tool_results = NULL,
			compaction_history = excluded.compaction_history
		WHERE (conversations.metadata -> '$.session') IS (excluded.metadata -> '$.session')
	`
	result, err := tx.NamedExecContext(ctx, conversationQuery, dbRecord)
	if err != nil {
		return errors.Wrap(err, "failed to save conversation record")
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.New("session cannot be assigned or changed on an existing conversation")
	}

	// Insert or update conversation summary with UPSERT to preserve created_at
	summaryQuery := `
		INSERT INTO conversation_summaries (
			id, cwd, message_count, first_message, summary, provider, metadata, usage, created_at, updated_at
		) VALUES (
			:id, :cwd, :message_count, :first_message, :summary, :provider, :metadata, :usage, :created_at, :updated_at
		)
		ON CONFLICT(id) DO UPDATE SET
			cwd = excluded.cwd,
			message_count = excluded.message_count,
			first_message = excluded.first_message,
			summary = excluded.summary,
			provider = excluded.provider,
			metadata = excluded.metadata,
			usage = excluded.usage,
			updated_at = excluded.updated_at
	`
	_, err = tx.NamedExecContext(ctx, summaryQuery, dbSummary)
	if err != nil {
		return errors.Wrap(err, "failed to save conversation summary")
	}
	if err := saveToolResults(ctx, tx, record); err != nil {
		return err
	}
	if err := saveMessages(ctx, tx, record, asRows); err != nil {
		return err
	}
	return artifacts.SaveReferences(ctx, tx, record.ID, record.ToolResults)
}

// LoadMetadata retrieves only persisted metadata, without decoding message or tool history.
func (s *Store) LoadMetadata(ctx context.Context, id string) (map[string]any, error) {
	var metadata JSONField[map[string]any]
	if err := s.db.Reader.GetContext(ctx, &metadata, "SELECT metadata FROM conversations WHERE id = ?", id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.Wrapf(conversations.ErrConversationNotFound, "%s", id)
		}
		return nil, errors.Wrap(err, "failed to load conversation metadata")
	}
	return metadata.Data, nil
}

// LoadSummary reads one conversation's summary row without its messages.
func (s *Store) LoadSummary(ctx context.Context, id string) (conversations.ConversationSummary, error) {
	var summary dbConversationSummary
	err := s.db.Reader.GetContext(ctx, &summary, `SELECT id, cwd, message_count, first_message, summary, provider,
		metadata, usage, created_at, updated_at, `+projectOf+` AS project_id FROM conversation_summaries WHERE id = ?`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return conversations.ConversationSummary{}, errors.Wrapf(conversations.ErrConversationNotFound, "%s", id)
	}
	if err != nil {
		return conversations.ConversationSummary{}, errors.Wrap(err, "failed to load conversation summary")
	}
	return summary.ToConversationSummary(), nil
}

// Load retrieves a conversation record by ID
func (s *Store) Load(ctx context.Context, id string) (conversations.ConversationRecord, error) {
	// One read transaction keeps the record and its tool results consistent.
	tx, err := s.db.Reader.BeginTxx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return conversations.ConversationRecord{}, errors.Wrap(err, "failed to begin conversation load")
	}
	defer tx.Rollback()

	var dbRecord dbConversationRecord
	query := `SELECT id, cwd, raw_messages, provider, usage,
		summary, created_at, updated_at, metadata, tool_results, compaction_history
		FROM conversations WHERE id = ?`
	err = tx.GetContext(ctx, &dbRecord, query, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return conversations.ConversationRecord{}, errors.Wrapf(conversations.ErrConversationNotFound, "%s", id)
		}
		return conversations.ConversationRecord{}, errors.Wrap(err, "failed to load conversation record")
	}

	record := dbRecord.ToConversationRecord()
	if err := loadMessages(ctx, tx, &record); err != nil {
		return conversations.ConversationRecord{}, err
	}
	record.ToolResults, err = loadToolResults(ctx, tx, id, record.ToolResults)
	if err != nil {
		return conversations.ConversationRecord{}, err
	}
	if err := loadRunnerAffinity(ctx, tx, &record); err != nil {
		return conversations.ConversationRecord{}, err
	}
	return record, nil
}

// ConversationRunnerAffinity returns the authoritative runner binding for a conversation.
func (s *Store) ConversationRunnerAffinity(ctx context.Context, conversationID string) (string, string, bool, error) {
	var affinity struct {
		RunnerID           string `db:"runner_id"`
		EnvironmentProfile string `db:"environment_profile"`
	}
	err := s.db.Reader.GetContext(ctx, &affinity, `
		SELECT runner_id, environment_profile
		FROM conversation_runner_affinity
		WHERE conversation_id = ?
	`, strings.TrimSpace(conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, errors.Wrap(err, "failed to load conversation runner affinity")
	}
	return affinity.RunnerID, affinity.EnvironmentProfile, true, nil
}

// BindConversationRunnerAffinity establishes authoritative affinity without moving an existing binding.
func (s *Store) BindConversationRunnerAffinity(ctx context.Context, conversationID, runnerID, environmentProfile string) error {
	conversationID = strings.TrimSpace(conversationID)
	runnerID = strings.TrimSpace(runnerID)
	environmentProfile = strings.TrimSpace(environmentProfile)
	if conversationID == "" {
		return errors.New("conversation id is required")
	}
	if runnerID == "" {
		return errors.New("runner id is required")
	}

	now := time.Now().UTC()
	result, err := s.db.Writer.ExecContext(ctx, `
		INSERT INTO conversation_runner_affinity (conversation_id, runner_id, environment_profile, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(conversation_id) DO UPDATE SET
			updated_at = excluded.updated_at
		WHERE conversation_runner_affinity.runner_id = excluded.runner_id
			AND conversation_runner_affinity.environment_profile = excluded.environment_profile
	`, conversationID, runnerID, environmentProfile, now, now)
	if err != nil {
		return errors.Wrap(err, "failed to bind conversation to runner")
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return errors.Wrap(err, "failed to inspect conversation runner binding")
	}
	if rows == 0 {
		return errors.New("conversation is already bound to another runner")
	}
	return nil
}

// Delete removes a conversation and its associated data
func (s *Store) Delete(ctx context.Context, id string) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin transaction")
	}
	defer tx.Rollback()

	removedArtifacts, err := artifacts.DeleteReferences(ctx, tx, id)
	if err != nil {
		return err
	}

	_, err = tx.ExecContext(ctx, "DELETE FROM runner_runs WHERE conversation_id = ?", id)
	if err != nil {
		return errors.Wrap(err, "failed to delete conversation runner run history")
	}

	// Runner affinity may exist before the first conversation record is saved, so it is
	// explicitly released only when central conversation deletion commits.
	_, err = tx.ExecContext(ctx, "DELETE FROM conversation_runner_affinity WHERE conversation_id = ?", id)
	if err != nil {
		return errors.Wrap(err, "failed to delete conversation runner affinity")
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM conversation_projects WHERE conversation_id = ?", id)
	if err != nil {
		return errors.Wrap(err, "failed to remove the conversation from its project")
	}

	if err := deleteSearchIndex(ctx, tx, id); err != nil {
		return err
	}

	// Delete from both conversation tables.
	_, err = tx.ExecContext(ctx, "DELETE FROM conversations WHERE id = ?", id)
	if err != nil {
		return errors.Wrap(err, "failed to delete conversation record")
	}

	_, err = tx.ExecContext(ctx, "DELETE FROM conversation_summaries WHERE id = ?", id)
	if err != nil {
		return errors.Wrap(err, "failed to delete conversation summary")
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	if err := artifacts.RemoveFiles(s.db.Path(), removedArtifacts); err != nil {
		logger.G(ctx).WithError(err).Warn("conversation deleted; orphan image files will be retried at startup")
	}
	return nil
}

// Query performs advanced queries with filtering, sorting, and pagination.
// Search sees only indexed conversations; non-searchable terms match nothing.
func (s *Store) Query(ctx context.Context, options conversations.QueryOptions) (conversations.QueryResult, error) {
	searchMatch := searchMatchExpression(options.SearchTerm)
	searching := searchMatch != ""
	if strings.TrimSpace(options.SearchTerm) == "" && options.SortBy == "relevance" {
		return conversations.QueryResult{}, errors.New("relevance sorting requires a search term")
	}
	if !searching && strings.TrimSpace(options.SearchTerm) != "" {
		cwds, err := listCWDs(ctx, s.db.Reader)
		if err != nil {
			return conversations.QueryResult{}, err
		}
		return conversations.QueryResult{
			ConversationSummaries: []conversations.ConversationSummary{},
			CWDs:                  cwds,
			QueryOptions:          options,
		}, nil
	}

	conditions := []string{}
	args := map[string]any{}

	if options.StartDate != nil {
		conditions = append(conditions, "created_at >= :start_date")
		args["start_date"] = *options.StartDate
	}

	if options.EndDate != nil {
		conditions = append(conditions, "created_at <= :end_date")
		args["end_date"] = *options.EndDate
	}

	if searching {
		args["search_match"] = searchMatch
	}

	if options.Provider != "" {
		conditions = append(conditions, "provider = :provider")
		args["provider"] = options.Provider
	}

	if options.CWD = strings.TrimSpace(options.CWD); options.CWD != "" {
		conditions = append(conditions, "cwd = :cwd")
		args["cwd"] = options.CWD
	}

	if options.RunnerID != "" {
		conditions = append(conditions, `EXISTS (
			SELECT 1 FROM conversation_runner_affinity affinity
			WHERE affinity.conversation_id = conversation_summaries.id
				AND affinity.runner_id = :runner_id
		)`)
		args["runner_id"] = options.RunnerID
	}

	if options.ProjectID != "" {
		conditions = append(conditions, "COALESCE("+projectOf+", '"+projects.Unassigned+"') = :project_id")
		args["project_id"] = options.ProjectID
	}

	sortOrder := "DESC"
	if options.SortOrder == "asc" {
		sortOrder = "ASC"
	}

	orderBy := "updated_at " + sortOrder
	ranked := false
	switch options.SortBy {
	case "createdAt":
		orderBy = "created_at " + sortOrder
	case "updatedAt":
		orderBy = "updated_at " + sortOrder
	case "messageCount":
		orderBy = "message_count " + sortOrder
	case "relevance":
		// Lower bm25 scores are better, so the most relevant first is ascending.
		scoreOrder := "ASC"
		if sortOrder == "ASC" {
			scoreOrder = "DESC"
		}
		orderBy = "search_score " + scoreOrder + ", updated_at DESC"
		ranked = true
	}

	with := ""
	from := "conversation_summaries"
	searchColumns := "0 AS search_match_count, 0 AS search_total"
	if searching {
		with = searchHitsCTE(ranked)
		from += " JOIN search_hits ON search_hits.conversation_id = conversation_summaries.id"
		searchColumns = "search_match_count, COUNT(*) OVER () AS search_total"
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	baseQuery := with + `SELECT id, cwd, message_count, first_message, summary, provider,
		metadata, usage, created_at, updated_at, ` + projectOf + ` AS project_id, ` + searchColumns + `
		FROM ` + from + where + " ORDER BY " + orderBy

	if options.Limit > 0 {
		baseQuery += " LIMIT :limit"
		args["limit"] = options.Limit

		if options.Offset > 0 {
			baseQuery += " OFFSET :offset"
			args["offset"] = options.Offset
		}
	}

	// Every read shares one snapshot, so match counts, totals, and snippets
	// agree even while the indexer replaces a conversation's entries.
	tx, err := s.db.Reader.BeginTxx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return conversations.QueryResult{}, errors.Wrap(err, "failed to begin conversation query")
	}
	defer tx.Rollback()

	var dbSummaries []dbSearchConversationSummary
	finalQuery, argsSlice, err := sqlx.Named(baseQuery, args)
	if err != nil {
		return conversations.QueryResult{}, errors.Wrap(err, "failed to build named query")
	}

	finalQuery = tx.Rebind(finalQuery)
	err = tx.SelectContext(ctx, &dbSummaries, finalQuery, argsSlice...)
	if err != nil {
		return conversations.QueryResult{}, errors.Wrap(err, "failed to execute query")
	}

	summaries := make([]conversations.ConversationSummary, len(dbSummaries))
	ids := make([]string, len(dbSummaries))
	for i, dbSummary := range dbSummaries {
		summaries[i] = dbSummary.ToConversationSummary()
		ids[i] = dbSummary.ID
	}
	if searching {
		matches, err := loadSearchMatches(ctx, tx, searchMatch, ids, min(options.SearchMatches, conversations.MaxSearchMatches))
		if err != nil {
			return conversations.QueryResult{}, err
		}
		for i := range summaries {
			summaries[i].Search = &conversations.ConversationSearchResult{
				MatchCount: dbSummaries[i].SearchMatchCount,
				Matches:    matches[summaries[i].ID],
			}
		}
	}

	// Search pages carry their total; only a page past the last match needs a count query.
	total := 0
	if searching && len(dbSummaries) > 0 {
		total = dbSummaries[0].SearchTotal
	} else if !searching || options.Offset > 0 {
		countArgs := make(map[string]any)
		for k, v := range args {
			if k != "limit" && k != "offset" {
				countArgs[k] = v
			}
		}
		finalCountQuery, countArgsSlice, err := sqlx.Named(with+"SELECT COUNT(*) FROM "+from+where, countArgs)
		if err != nil {
			return conversations.QueryResult{}, errors.Wrap(err, "failed to build named count query")
		}
		err = tx.GetContext(ctx, &total, tx.Rebind(finalCountQuery), countArgsSlice...)
		if err != nil {
			return conversations.QueryResult{}, errors.Wrap(err, "failed to get total count")
		}
	}

	cwds, err := listCWDs(ctx, tx)
	if err != nil {
		return conversations.QueryResult{}, err
	}

	return conversations.QueryResult{
		ConversationSummaries: summaries,
		Total:                 total,
		CWDs:                  cwds,
		QueryOptions:          options,
	}, nil
}

func listCWDs(ctx context.Context, queryer sqlx.QueryerContext) ([]string, error) {
	var cwds []string
	err := sqlx.SelectContext(ctx, queryer, &cwds, `
		SELECT DISTINCT cwd
		FROM conversation_summaries
		WHERE TRIM(cwd) <> ''
		ORDER BY LOWER(cwd), cwd
	`)
	if err != nil {
		return nil, errors.Wrap(err, "failed to list conversation working directories")
	}
	return cwds, nil
}

// Close releases nothing: the database belongs to the caller of NewStore.
func (s *Store) Close() error {
	return nil
}
