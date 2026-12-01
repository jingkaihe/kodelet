package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261201130000CreateConversationToolResults stores each structured tool result as its own row.
func Migration20261201130000CreateConversationToolResults() db.Migration {
	return db.Migration{
		Version:     20261201130000,
		Description: "Create conversation tool results",
		Up: func(tx *sql.Tx) error {
			// Saves move results here from conversations.tool_results and clear it.
			_, err := tx.Exec(`
				CREATE TABLE conversation_tool_results (
					conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
					tool_call_id TEXT NOT NULL,
					result TEXT NOT NULL,
					PRIMARY KEY (conversation_id, tool_call_id)
				);

				CREATE TRIGGER conversation_tool_results_conversation_deleted
					AFTER DELETE ON conversations
				BEGIN
					DELETE FROM conversation_tool_results WHERE conversation_id = OLD.id;
				END;
			`)
			return errors.Wrap(err, "failed to create conversation tool results")
		},
		Down: func(tx *sql.Tx) error {
			// Pack rows back into the legacy column so older versions still see them.
			_, err := tx.Exec(`
				UPDATE conversations SET tool_results = (
					SELECT json_group_object(r.tool_call_id, json(r.result))
					FROM conversation_tool_results r WHERE r.conversation_id = conversations.id
				)
				WHERE tool_results IS NULL
					AND id IN (SELECT conversation_id FROM conversation_tool_results);

				DROP TRIGGER IF EXISTS conversation_tool_results_conversation_deleted;
				DROP TABLE IF EXISTS conversation_tool_results;
			`)
			return errors.Wrap(err, "failed to drop conversation tool results")
		},
	}
}
