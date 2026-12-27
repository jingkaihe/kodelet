package projects

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/db"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"
)

const selectProjects = `SELECT id, name, COALESCE(runner_id, '') AS runner_id, cwd, profile, environment_profile,
	created_at, updated_at, (
		SELECT COUNT(*) FROM conversation_projects membership
		JOIN conversation_summaries saved ON saved.id = membership.conversation_id
		WHERE membership.project_id = projects.id
	) AS conversation_count
	FROM projects`

// selectFamily lists a saved conversation and every one started below it.
const selectFamily = `WITH RECURSIVE family(id) AS (
	SELECT id FROM conversation_summaries WHERE id = ?
	UNION
	SELECT child.id FROM conversation_summaries child
	JOIN family ON json_extract(child.metadata, '$.` + convtypes.ParentConversationIDMetadataKey + `') = family.id
) SELECT id FROM family`

// Store persists projects and conversation membership.
type Store struct{ db *db.DB }

// NewStore returns a store backed by database, which the caller owns and closes.
func NewStore(database *db.DB) *Store {
	return &Store{db: database}
}

// List returns every project ordered by name.
func (s *Store) List(ctx context.Context) ([]Project, error) {
	projects := []Project{}
	err := s.db.Reader.SelectContext(ctx, &projects, selectProjects+" ORDER BY LOWER(name), created_at")
	return projects, errors.Wrap(err, "failed to list projects")
}

// Get returns one project, or ErrNotFound.
func (s *Store) Get(ctx context.Context, id string) (Project, error) {
	return get(ctx, s.db.Reader, id)
}

func get(ctx context.Context, queryer sqlx.QueryerContext, id string) (Project, error) {
	return load[Project](ctx, queryer, ErrNotFound, selectProjects+" WHERE id = ?", strings.TrimSpace(id))
}

// find reads one row, or returns nil when there is none.
func find[Row any](ctx context.Context, queryer sqlx.QueryerContext, query string, arguments ...any) (*Row, error) {
	var row Row
	err := sqlx.GetContext(ctx, queryer, &row, query, arguments...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // A missing row is an ordinary answer.
	}
	return &row, errors.Wrap(err, "failed to load from the project store")
}

// load reads one row, or returns missing when there is none.
func load[Row any](ctx context.Context, queryer sqlx.QueryerContext, missing error, query string, arguments ...any) (Row, error) {
	row, err := find[Row](ctx, queryer, query, arguments...)
	if row == nil {
		return *new(Row), missing
	}
	return *row, err
}

// requireProject reports ErrNotFound when a write matched no project.
func requireProject(result sql.Result, err error) error {
	if err != nil {
		return errors.Wrap(err, "failed to save the project change")
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return ErrNotFound
	}
	return errors.Wrap(err, "failed to inspect the project change")
}

// Create saves a project with normalized settings, and optionally adds its
// folder's unassigned conversations.
func (s *Store) Create(ctx context.Context, request CreateRequest) (Project, error) {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return Project{}, errors.Wrap(err, "failed to begin creating the project")
	}
	defer tx.Rollback()
	id, now := convtypes.GenerateID(), time.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO projects
		(id, name, runner_id, cwd, profile, environment_profile, created_at, updated_at)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?)`,
		id, request.Name, request.RunnerID, request.CWD, request.Profile, request.EnvironmentProfile, now, now)
	if err != nil {
		return Project{}, errors.Wrap(err, "failed to create project")
	}
	if request.IncludeFolderConversations && request.CWD != "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO conversation_projects (conversation_id, project_id, created_at)
			SELECT saved.id, ?, ? FROM conversation_summaries saved
			JOIN conversation_runner_affinity affinity ON affinity.conversation_id = saved.id
			WHERE saved.cwd = ? AND affinity.runner_id = ?
			ON CONFLICT(conversation_id) DO NOTHING`, id, now, request.CWD, request.RunnerID)
		if err != nil {
			return Project{}, errors.Wrap(err, "failed to add the folder's conversations to the project")
		}
	}
	project, err := get(ctx, tx, id)
	if err != nil {
		return Project{}, err
	}
	return project, errors.Wrap(tx.Commit(), "failed to save project")
}

// Update replaces a project's settings with normalized ones. Existing
// conversations keep their own.
func (s *Store) Update(ctx context.Context, id string, settings Settings) (Project, error) {
	err := requireProject(s.db.Writer.ExecContext(ctx, `UPDATE projects SET name = ?, runner_id = NULLIF(?, ''), cwd = ?,
		profile = ?, environment_profile = ?, updated_at = ? WHERE id = ?`,
		settings.Name, settings.RunnerID, settings.CWD, settings.Profile, settings.EnvironmentProfile, time.Now().UTC(), id))
	if err != nil {
		return Project{}, err
	}
	return s.Get(ctx, id)
}

// Delete removes a project and keeps its conversations. It returns ErrActive
// while one of them is running.
func (s *Store) Delete(ctx context.Context, id string) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin deleting the project")
	}
	defer tx.Rollback()
	var active bool
	err = tx.GetContext(ctx, &active, `SELECT EXISTS(
		SELECT 1 FROM chat_turns turn
		JOIN conversation_projects membership ON membership.conversation_id = turn.conversation_id
		WHERE membership.project_id = ? AND turn.status IN ('accepted', 'running')
	)`, id)
	if err != nil {
		return errors.Wrap(err, "failed to check whether the project is in use")
	}
	if active {
		return ErrActive
	}
	if err := requireProject(tx.ExecContext(ctx, "DELETE FROM projects WHERE id = ?", id)); err != nil {
		return err
	}
	return errors.Wrap(tx.Commit(), "failed to save the project deletion")
}

// Membership returns a conversation's project, empty for none, and whether the
// conversation has been saved.
func (s *Store) Membership(ctx context.Context, conversationID string) (projectID string, saved bool, err error) {
	var row struct {
		ProjectID string `db:"project_id"`
		Saved     bool   `db:"saved"`
	}
	err = s.db.Reader.GetContext(ctx, &row, `SELECT
		COALESCE((SELECT project_id FROM conversation_projects WHERE conversation_id = ?), '') AS project_id,
		EXISTS(SELECT 1 FROM conversation_summaries WHERE id = ?) AS saved`, conversationID, conversationID)
	return row.ProjectID, row.Saved, errors.Wrap(err, "failed to load the conversation's project")
}

// Assign moves a saved conversation, and those started below it, to a project.
// An empty project ID removes them from theirs.
func (s *Store) Assign(ctx context.Context, conversationID, projectID string) error {
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin changing the conversation's project")
	}
	defer tx.Rollback()
	var family []string
	if err := tx.SelectContext(ctx, &family, selectFamily, conversationID); err != nil {
		return errors.Wrap(err, "failed to load the conversation")
	}
	if len(family) == 0 {
		return ErrConversationNotFound
	}
	for _, id := range family {
		if projectID != "" {
			err = Join(ctx, tx, id, projectID)
		} else {
			_, err = tx.ExecContext(ctx, "DELETE FROM conversation_projects WHERE conversation_id = ?", id)
			err = errors.Wrap(err, "failed to remove the conversation from its project")
		}
		if err != nil {
			return err
		}
	}
	return errors.Wrap(tx.Commit(), "failed to save the conversation's project")
}

// Join records a conversation's project in the caller's transaction. The
// conversation may be unsaved, so its first turn's admission can record it.
func Join(ctx context.Context, tx *sqlx.Tx, conversationID, projectID string) error {
	return requireProject(tx.ExecContext(ctx, `INSERT INTO conversation_projects (conversation_id, project_id, created_at)
		SELECT ?, id, ? FROM projects WHERE id = ?
		ON CONFLICT(conversation_id) DO UPDATE SET project_id = excluded.project_id`,
		conversationID, time.Now().UTC(), projectID))
}
