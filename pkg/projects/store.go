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

// familyCTE selects a conversation and every conversation started below it.
const familyCTE = `WITH RECURSIVE family(id) AS (
	SELECT ?
	UNION
	SELECT child.id FROM conversation_summaries child
	JOIN family ON json_extract(child.metadata, '$.` + convtypes.ParentConversationIDMetadataKey + `') = family.id
)`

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
	var project Project
	err := sqlx.GetContext(ctx, queryer, &project, selectProjects+" WHERE id = ?", strings.TrimSpace(id))
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	return project, errors.Wrap(err, "failed to load project")
}

// Create saves a project and optionally adds its folder's unassigned conversations.
func (s *Store) Create(ctx context.Context, request CreateRequest) (Project, error) {
	settings, err := request.Normalize()
	if err != nil {
		return Project{}, err
	}
	tx, err := s.db.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return Project{}, errors.Wrap(err, "failed to begin creating the project")
	}
	defer tx.Rollback()
	id, now := convtypes.GenerateID(), time.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO projects
		(id, name, runner_id, cwd, profile, environment_profile, created_at, updated_at)
		VALUES (?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?)`,
		id, settings.Name, settings.RunnerID, settings.CWD, settings.Profile, settings.EnvironmentProfile, now, now)
	if err != nil {
		return Project{}, errors.Wrap(err, "failed to create project")
	}
	if request.IncludeFolderConversations && settings.CWD != "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO conversation_projects (conversation_id, project_id, created_at)
			SELECT saved.id, ?, ? FROM conversation_summaries saved
			JOIN conversation_runner_affinity affinity ON affinity.conversation_id = saved.id
			WHERE saved.cwd = ? AND affinity.runner_id = ?
			ON CONFLICT(conversation_id) DO NOTHING`, id, now, settings.CWD, settings.RunnerID)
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

// Update replaces a project's settings. Existing conversations keep their own.
func (s *Store) Update(ctx context.Context, id string, settings Settings) (Project, error) {
	settings, err := settings.Normalize()
	if err != nil {
		return Project{}, err
	}
	result, err := s.db.Writer.ExecContext(ctx, `UPDATE projects SET name = ?, runner_id = NULLIF(?, ''), cwd = ?,
		profile = ?, environment_profile = ?, updated_at = ? WHERE id = ?`,
		settings.Name, settings.RunnerID, settings.CWD, settings.Profile, settings.EnvironmentProfile, time.Now().UTC(), id)
	if err != nil {
		return Project{}, errors.Wrap(err, "failed to update project")
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		if err != nil {
			return Project{}, errors.Wrap(err, "failed to inspect the project update")
		}
		return Project{}, ErrNotFound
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
	result, err := tx.ExecContext(ctx, "DELETE FROM projects WHERE id = ?", id)
	if err != nil {
		return errors.Wrap(err, "failed to delete project")
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		if err != nil {
			return errors.Wrap(err, "failed to inspect the project deletion")
		}
		return ErrNotFound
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
	var saved bool
	if err := tx.GetContext(ctx, &saved, "SELECT EXISTS(SELECT 1 FROM conversation_summaries WHERE id = ?)", conversationID); err != nil {
		return errors.Wrap(err, "failed to load the conversation")
	}
	if !saved {
		return ErrConversationNotFound
	}
	if projectID == "" {
		_, err = tx.ExecContext(ctx, familyCTE+" DELETE FROM conversation_projects WHERE conversation_id IN (SELECT id FROM family)", conversationID)
	} else {
		if _, err := get(ctx, tx, projectID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, familyCTE+` INSERT INTO conversation_projects (conversation_id, project_id, created_at)
			SELECT id, ?, ? FROM family WHERE TRUE
			ON CONFLICT(conversation_id) DO UPDATE SET project_id = excluded.project_id, created_at = excluded.created_at
			WHERE conversation_projects.project_id <> excluded.project_id`, conversationID, projectID, time.Now().UTC())
	}
	if err != nil {
		return errors.Wrap(err, "failed to change the conversation's project")
	}
	return errors.Wrap(tx.Commit(), "failed to save the conversation's project")
}

// Join records a new conversation's project in the caller's transaction, so
// membership is saved with the admission of its first turn.
func Join(ctx context.Context, tx *sqlx.Tx, conversationID, projectID string) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO conversation_projects (conversation_id, project_id, created_at)
		SELECT ?, id, ? FROM projects WHERE id = ?
		ON CONFLICT(conversation_id) DO UPDATE SET project_id = excluded.project_id`,
		conversationID, time.Now().UTC(), projectID)
	if err != nil {
		return errors.Wrap(err, "failed to add the conversation to its project")
	}
	count, err := result.RowsAffected()
	if err != nil {
		return errors.Wrap(err, "failed to inspect the conversation's project")
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}
