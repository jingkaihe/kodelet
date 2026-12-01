package migrations

import (
	"database/sql"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/pkg/errors"
)

// Migration20261201140000CreateConversationMessages stores each history item as its own row.
func Migration20261201140000CreateConversationMessages() db.Migration {
	return db.Migration{
		Version:     20261201140000,
		Description: "Create conversation messages",
		Up: func(tx *sql.Tx) error {
			// Segments number the compaction archive, then the active history.
			_, err := tx.Exec(`
				CREATE TABLE conversation_messages (
					conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
					segment INTEGER NOT NULL,
					position INTEGER NOT NULL,
					digest BLOB NOT NULL,
					item TEXT NOT NULL,
					PRIMARY KEY (conversation_id, segment, position)
				);

				CREATE TRIGGER conversation_messages_conversation_deleted
					AFTER DELETE ON conversations
				BEGIN
					DELETE FROM conversation_messages WHERE conversation_id = OLD.id;
				END;
			`)
			return errors.Wrap(err, "failed to create conversation messages")
		},
		Down: func(tx *sql.Tx) error {
			// Pack rows back into the legacy columns, as blobs like the store writes.
			_, err := tx.Exec(`
				UPDATE conversations SET
					raw_messages = CAST((
						SELECT json_group_array(json(m.item) ORDER BY m.position)
						FROM conversation_messages m
						WHERE m.conversation_id = conversations.id
							AND m.segment = coalesce(json_array_length(CAST(conversations.compaction_history AS TEXT), '$.segments'), 0)
					) AS BLOB),
					compaction_history = CASE WHEN compaction_history IS NULL THEN NULL ELSE CAST(json_set(
						CAST(compaction_history AS TEXT), '$.segments', json((
							SELECT json_group_array(json(json_set(s.value, '$.rawMessages', json((
								SELECT json_group_array(json(m.item) ORDER BY m.position)
								FROM conversation_messages m
								WHERE m.conversation_id = conversations.id AND m.segment = s.key
							)))) ORDER BY s.key)
							FROM json_each(CAST(compaction_history AS TEXT), '$.segments') s
						))
					) AS BLOB) END
				WHERE id IN (SELECT conversation_id FROM conversation_messages);

				DROP TRIGGER IF EXISTS conversation_messages_conversation_deleted;
				DROP TABLE IF EXISTS conversation_messages;
			`)
			return errors.Wrap(err, "failed to drop conversation messages")
		},
	}
}
