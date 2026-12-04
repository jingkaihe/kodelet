# Conversations and steering

## Conversation management

```bash
# List or search conversations
kodelet conversation list
kodelet conversation list --search "keyword"
kodelet conversation search database migration
kodelet conversation search '"release notes"' --cwd /srv/project --json

# Read-only SQL over every event of every conversation
kodelet conversation query "SELECT conversation_id, entry_index, kind, content FROM events WHERE kind = 'tool-result' AND is_error LIMIT 5"
kodelet conversation query --json --max-rows 500 "SELECT tool_name, count(*) FROM events WHERE kind = 'tool-use' GROUP BY tool_name"

# View conversation
kodelet conversation show <id>
kodelet conversation show <id> --format markdown
kodelet conversation show <id> --format json
kodelet conversation show <id> --format raw
kodelet conversation show <id> --stats-only
kodelet conversation show <id> --no-header

# Delete or fork
kodelet conversation delete <id>
kodelet conversation fork [id]

# Move runner/directory; omit :<cwd> to keep the saved directory
kodelet conversation move <id> <runner-id>[:<cwd>] [--no-confirm]

# Rename without invoking the model
kodelet run --resume <id> "/rename New conversation name"
kodelet run --follow "/rename New name for the latest conversation"
```

`conversation search` finds past conversations by title, ID, or workspace, and by your messages, the agent's replies, and the commands and files it worked with, listing the best matches first with highlighted excerpts. Tool output isn't searched. Words also match longer words that start with them, `"quoted text"` matches an exact phrase, and all words must appear in the same message. `conversation list --search`, the Web UI search, and the TUI conversation picker (`Ctrl+L` or `/sessions`) use the same matching.

`conversation query` runs one read-only `SELECT`, `WITH`, or `VALUES` statement against the server's conversation event log (`conversation-events.db`): `conversations(id, parent_id, title, cwd, runner_id, provider, created_at, updated_at, event_count, segment_count)`, `events(id, conversation_id, entry_index, segment, role, kind, tool_name, tool_call_id, is_error, content, content_bytes, created_at)`, and the FTS5 index `events_fts(content)` joined on `events.id = events_fts.rowid`. Events cover thinking, tool calls, tool output, and compaction summaries; `entry_index` matches `conversation search` positions, and times are UTC in SQLite's `datetime()` format. Queries time out after 10 seconds and return at most `--max-rows` (default 100) rows. The [memory extension](../../../extensions/memory/README.md) gives agents the same log as `memory_search` and `memory_query`, plus an opt-in `memory_recall`.

`conversation move` supports legacy history and registered offline runners. It preserves history and settings, copies no files, and does not check destination readiness. Finish or stop active work first. The command displays the move before confirmation; `--no-confirm` skips the prompt.

Persisted conversations are named deterministically from the first user message, with whitespace folded and generated names limited to 100 characters. The generated name remains stable across later saves and context compaction. Use `/rename <name>` in terminal chat, ACP, or the Web UI, or use the `kodelet run --resume/--follow` forms above; an explicit rename takes precedence and does not invoke an LLM.

`conversation fork` is an experimental branching workflow. It copies the specified conversation, or the most recent conversation when no ID is provided, with its transcript and execution context; it resets cumulative usage. Extension state keyed by conversation ID is not copied. Typical use:

1. Ensure clean git status.
2. Fork the conversation to try a different approach.
3. If it does not work, reset the worktree and continue with the original.

Output formats for `conversation show`:

| Format | Description |
| --- | --- |
| `text` | Human-readable output (default). |
| `markdown` | Markdown transcript with rendered tool calls/results. |
| `json` | Structured JSON with id, provider, summary, usage, and messages. |
| `raw` | Full `ConversationRecord` dump including raw messages, tool results, and metadata. |

Text, Markdown, and JSON omit hidden extension follow-ups. Visible follow-ups have an `Extension: <id>` text label; JSON uses `role: "extension"` and prefixes `content` with that attribution. Raw output and `conversation export <id> [path]` retain hidden follow-ups and metadata.

## Steering autonomous work

```bash
kodelet steer --follow "great job, but please add tests"
kodelet steer --conversation-id ID "needs improvement on error handling"
```

## Streamlit ACP example

`examples/streamlit-acp/` communicates with `kodelet acp` using Agent Client Protocol for structured assistant and tool events.

Run from a cloned repo:

```bash
uv run skills/kodelet/examples/streamlit-acp/main.py
```

Run directly from GitHub:

```bash
uv run https://raw.githubusercontent.com/jingkaihe/kodelet/refs/heads/main/skills/kodelet/examples/streamlit-acp/main.py
```
