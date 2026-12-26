package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261226120000CreateProjects adds projects and conversation membership.
func Migration20261226120000CreateProjects() db.Migration {
	return db.Migration{
		Version:     20261226120000,
		Description: "Create projects that group conversations",
		Up: func(tx *sql.Tx) error {
			// Membership has no conversation foreign key: like runner affinity, it
			// is recorded when the first turn is admitted, before the conversation
			// is saved.
			_, err := tx.Exec(`
				CREATE TABLE projects (
					id TEXT PRIMARY KEY,
					name TEXT NOT NULL,
					runner_id TEXT REFERENCES runner_registrations(id) ON DELETE SET NULL,
					cwd TEXT NOT NULL DEFAULT '',
					profile TEXT NOT NULL DEFAULT '',
					environment_profile TEXT NOT NULL DEFAULT '',
					created_at DATETIME NOT NULL,
					updated_at DATETIME NOT NULL
				);
				CREATE TABLE conversation_projects (
					conversation_id TEXT PRIMARY KEY,
					project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
					created_at DATETIME NOT NULL
				);
				CREATE INDEX idx_conversation_projects_project ON conversation_projects(project_id);`)
			return errors.Wrap(err, "failed to create project tables")
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec("DROP TABLE IF EXISTS conversation_projects; DROP TABLE IF EXISTS projects;")
			return errors.Wrap(err, "failed to drop project tables")
		},
	}
}
