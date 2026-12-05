// Package eventlog projects saved conversations into a read-only SQL event
// log, kept in its own SQLite database so agents can query their history
// without access to anything else the daemon stores.
//
// The projection is a cache: it is rebuilt from saved conversations whenever
// its schema or extraction rules change.
package eventlog

import (
	"context"
	"strconv"
	"strings"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/db"
)

const (
	// FileName is the event log database, kept beside storage.db.
	FileName = "conversation-events.db"

	// schemaVersion is stored in PRAGMA user_version. A different value
	// drops and recreates every table.
	schemaVersion = 3

	// ProjectionVersion identifies the event extraction rules. Changing it
	// re-indexes every conversation.
	ProjectionVersion = 2
)

// Schema documents the tables agents can query. Keep it in sync with
// schemaSQL and the memory extension's tool description.
const Schema = `conversations(id, parent_id, title, cwd, runner_id, provider, created_at, updated_at, event_count, segment_count)
events(id, conversation_id, entry_index, segment, role, kind, tool_name, tool_call_id, is_error, content, content_bytes, created_at)
events_fts(content)  -- FTS5 over events.content; join with events.id = events_fts.rowid`

const schemaSQL = `
CREATE TABLE conversations (
	id TEXT PRIMARY KEY,
	parent_id TEXT,
	title TEXT NOT NULL,
	cwd TEXT,
	runner_id TEXT,
	provider TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	event_count INTEGER NOT NULL,
	segment_count INTEGER NOT NULL
);
CREATE INDEX conversations_updated_at ON conversations(updated_at);
CREATE INDEX conversations_cwd ON conversations(cwd);
CREATE INDEX conversations_parent_id ON conversations(parent_id);

CREATE TABLE events (
	id INTEGER PRIMARY KEY,
	conversation_id TEXT NOT NULL,
	entry_index INTEGER NOT NULL,
	segment INTEGER NOT NULL,
	role TEXT NOT NULL,
	kind TEXT NOT NULL,
	tool_name TEXT,
	tool_call_id TEXT,
	is_error INTEGER NOT NULL DEFAULT 0,
	content TEXT NOT NULL,
	content_bytes INTEGER NOT NULL,
	created_at TEXT,
	digest TEXT NOT NULL,
	UNIQUE (conversation_id, entry_index)
);
CREATE INDEX events_kind ON events(kind, tool_name);
CREATE INDEX events_tool_call ON events(tool_call_id);

CREATE VIRTUAL TABLE events_fts USING fts5(
	content,
	content = 'events',
	content_rowid = 'id',
	tokenize = 'unicode61 remove_diacritics 2'
);
-- Store.Replace indexes inserted events with one statement: a trigger would
-- run inside each insert's statement savepoint, where FTS5 flushes its
-- pending terms, writing and then merging one index segment per event.
CREATE TRIGGER events_ad AFTER DELETE ON events BEGIN
	INSERT INTO events_fts(events_fts, rowid, content) VALUES ('delete', old.id, old.content);
END;
CREATE TRIGGER events_au AFTER UPDATE ON events BEGIN
	INSERT INTO events_fts(events_fts, rowid, content) VALUES ('delete', old.id, old.content);
	INSERT INTO events_fts(rowid, content) VALUES (new.id, new.content);
END;

CREATE TABLE index_state (
	conversation_id TEXT PRIMARY KEY,
	source_updated_at TEXT NOT NULL,
	source_cwd TEXT NOT NULL,
	source_runner_id TEXT NOT NULL,
	projection_version INTEGER NOT NULL
);
`

// ensureSchema creates the schema, or drops and recreates every object when
// the database was built by another schema version.
func ensureSchema(ctx context.Context, database *db.DB) error {
	var version int
	if err := database.Writer.GetContext(ctx, &version, `PRAGMA user_version`); err != nil {
		return errors.Wrap(err, "failed to read the event log schema version")
	}
	if version == schemaVersion {
		return nil
	}
	tx, err := database.Writer.BeginTxx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "failed to begin event log schema creation")
	}
	defer tx.Rollback()
	// Drop triggers, then virtual tables, which remove their shadow tables,
	// then whatever tables remain.
	for _, step := range []struct{ kind, query string }{
		{kind: "TRIGGER", query: `SELECT name FROM sqlite_master WHERE type = 'trigger'`},
		{kind: "TABLE", query: `SELECT name FROM sqlite_master WHERE type = 'table' AND sql LIKE 'CREATE VIRTUAL TABLE%'`},
		{kind: "TABLE", query: `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`},
	} {
		var names []string
		if err := tx.SelectContext(ctx, &names, step.query); err != nil {
			return errors.Wrap(err, "failed to list event log objects")
		}
		for _, name := range names {
			if _, err := tx.ExecContext(ctx, "DROP "+step.kind+" IF EXISTS "+quoteIdentifier(name)); err != nil {
				return errors.Wrapf(err, "failed to drop event log object %s", name)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
		return errors.Wrap(err, "failed to create the event log schema")
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = `+strconv.Itoa(schemaVersion)); err != nil {
		return errors.Wrap(err, "failed to record the event log schema version")
	}
	return errors.Wrap(tx.Commit(), "failed to commit the event log schema")
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
