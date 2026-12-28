package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261228120000AddPanelSidebar saves each version's optional section.
func Migration20261228120000AddPanelSidebar() db.Migration {
	return db.Migration{
		Version:     20261228120000,
		Description: "Save sidebar sections on project panel versions",
		Up: func(tx *sql.Tx) error {
			// SQLite orders equal index keys by rowid, so reading the first
			// matching items need not sort the collection's JSON documents.
			_, err := tx.Exec(`
				ALTER TABLE project_panel_versions ADD COLUMN sidebar_json TEXT
					CHECK (sidebar_json IS NULL OR json_valid(sidebar_json));
				CREATE INDEX idx_project_items_collection ON project_items(project_id, collection);`)
			return errors.Wrap(err, "failed to add panel sidebar sections")
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
				DROP INDEX idx_project_items_collection;
				ALTER TABLE project_panel_versions DROP COLUMN sidebar_json;`)
			return errors.Wrap(err, "failed to remove panel sidebar sections")
		},
	}
}
