package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261227120000CreateProjectData adds the JSON items that a project's
// agents, panels and users share, and the earlier values that undo restores.
func Migration20261227120000CreateProjectData() db.Migration {
	return db.Migration{
		Version:     20261227120000,
		Description: "Create project data collections, items and history",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				ALTER TABLE projects ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
				CREATE TABLE project_collections (
					project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
					name TEXT NOT NULL,
					description TEXT NOT NULL,
					schema_json TEXT NOT NULL DEFAULT '',
					version INTEGER NOT NULL,
					deleted_at DATETIME,
					created_at DATETIME NOT NULL,
					updated_at DATETIME NOT NULL,
					PRIMARY KEY (project_id, name)
				);
				CREATE TABLE project_items (
					project_id TEXT NOT NULL,
					collection TEXT NOT NULL,
					id TEXT NOT NULL,
					data TEXT NOT NULL CHECK (json_valid(data)),
					version INTEGER NOT NULL,
					updated_by TEXT NOT NULL,
					created_at DATETIME NOT NULL,
					updated_at DATETIME NOT NULL,
					PRIMARY KEY (project_id, collection, id),
					FOREIGN KEY (project_id, collection)
						REFERENCES project_collections(project_id, name) ON DELETE CASCADE
				);
				CREATE TABLE project_item_history (
					project_id TEXT NOT NULL,
					collection TEXT NOT NULL,
					id TEXT NOT NULL,
					version INTEGER NOT NULL,
					data TEXT NOT NULL,
					updated_by TEXT NOT NULL,
					replaced_by INTEGER NOT NULL,
					replaced_by_actor TEXT NOT NULL,
					replaced_at DATETIME NOT NULL,
					PRIMARY KEY (project_id, collection, id, version),
					FOREIGN KEY (project_id, collection)
						REFERENCES project_collections(project_id, name) ON DELETE CASCADE
				);
				CREATE INDEX idx_project_item_history_change ON project_item_history(project_id, replaced_by);
				CREATE INDEX idx_project_item_history_replaced_at ON project_item_history(replaced_at);`)
			return errors.Wrap(err, "failed to create project data tables")
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				DROP TABLE IF EXISTS project_item_history;
				DROP TABLE IF EXISTS project_items;
				DROP TABLE IF EXISTS project_collections;
				ALTER TABLE projects DROP COLUMN revision;`)
			return errors.Wrap(err, "failed to drop project data tables")
		},
	}
}
