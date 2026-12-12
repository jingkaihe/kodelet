package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261212120000AddTurnErrorCode retains actionable errors on reconnect.
func Migration20261212120000AddTurnErrorCode() db.Migration {
	return db.Migration{
		Version:     20261212120000,
		Description: "Retain error codes on conversation turn receipts",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec("ALTER TABLE chat_turns ADD COLUMN error_code TEXT NOT NULL DEFAULT ''")
			return errors.Wrap(err, "failed to add turn error code")
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec("ALTER TABLE chat_turns DROP COLUMN error_code")
			return errors.Wrap(err, "failed to drop turn error code")
		},
	}
}
