package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261227130000CreateProjectPanels adds the web pages that agents
// write for a project, with their earlier versions.
func Migration20261227130000CreateProjectPanels() db.Migration {
	return db.Migration{
		Version:     20261227130000,
		Description: "Create project panels and their versions",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				CREATE TABLE project_panels (
					id TEXT PRIMARY KEY,
					project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
					name TEXT NOT NULL,
					title TEXT NOT NULL,
					icon TEXT NOT NULL DEFAULT '',
					position INTEGER NOT NULL,
					version INTEGER NOT NULL,
					approved_sites_json TEXT NOT NULL DEFAULT '[]',
					created_at DATETIME NOT NULL,
					updated_at DATETIME NOT NULL,
					UNIQUE (project_id, name)
				);
				CREATE TABLE project_panel_versions (
					panel_id TEXT NOT NULL REFERENCES project_panels(id) ON DELETE CASCADE,
					version INTEGER NOT NULL,
					html_gzip BLOB NOT NULL,
					sites_json TEXT NOT NULL DEFAULT '[]',
					note TEXT NOT NULL DEFAULT '',
					created_by TEXT NOT NULL,
					created_at DATETIME NOT NULL,
					PRIMARY KEY (panel_id, version)
				);`)
			return errors.Wrap(err, "failed to create project panel tables")
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec("DROP TABLE IF EXISTS project_panel_versions; DROP TABLE IF EXISTS project_panels;")
			return errors.Wrap(err, "failed to drop project panel tables")
		},
	}
}
