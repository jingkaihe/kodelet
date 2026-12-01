package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261201120000AddArtifactCheckpoints records the saved conversation version containing each image reference.
func Migration20261201120000AddArtifactCheckpoints() db.Migration {
	return db.Migration{
		Version:     20261201120000,
		Description: "Add image artifact reference checkpoints",
		Up: func(tx *sql.Tx) error {
			// Holds conversations.updated_at; NULL means unverified.
			_, err := tx.Exec(`ALTER TABLE conversation_artifacts ADD COLUMN checkpointed_at DATETIME`)
			return errors.Wrap(err, "failed to add artifact reference checkpoints")
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE conversation_artifacts DROP COLUMN checkpointed_at`)
			return errors.Wrap(err, "failed to drop artifact reference checkpoints")
		},
	}
}
