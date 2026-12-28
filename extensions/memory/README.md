# Memory extension

`kodelet-extension-memory` lets agents recall past work. It searches and queries an event log of every saved Kodelet conversation: user and assistant messages, thinking, tool calls, tool output, and compaction summaries. Nothing is summarized ahead of time; agents look up exactly what a task needs, when it needs it.

The standalone installer and Linux packages include it. Runners discover it on `PATH`, so it is available in every conversation once installed.

## Tools

| Tool | Use |
| --- | --- |
| `memory_search` | Find the best-matching events, grouped by conversation, with entry numbers and highlighted excerpts. Searches tool output and errors too, and this conversation's history from before compaction. Skips this conversation's latest messages, which the agent can already see, and the agents it started unless `include_current` is set. |
| `memory_query` | Run one read-only SQL query over the event log, for example to read the events around a search hit, find the latest value of a setting, or count failures of a command. |
| `memory_recall` | Opt-in. Hand a broad question to a read-only agent that uses the two tools above and returns a short answer with cited evidence. |

Evidence is cited as `<conversation_id> #<entry_index>`, so an agent can check any citation with one query:

```sql
SELECT entry_index, role, kind, tool_name, content
FROM events
WHERE conversation_id = 'ID' AND entry_index BETWEEN 37 AND 46
ORDER BY entry_index
```

## Event log

The Kodelet server keeps the event log in `conversation-events.db` beside `storage.db` and updates it from saved conversations in the background and before each query. It holds only these tables, so queries cannot reach credentials or other server data:

```text
conversations(id, parent_id, title, cwd, runner_id, provider, created_at, updated_at, event_count, segment_count)
events(id, conversation_id, entry_index, segment, role, kind, tool_name, tool_call_id, is_error, content, content_bytes, created_at)
events_fts(content)  -- FTS5 over events.content; join with events.id = events_fts.rowid
```

- `entry_index` numbers a conversation's transcript entries from 0 and matches `kodelet conversation search` positions.
- `kind` is `text`, `thinking`, `tool-use`, `tool-result`, `compaction`, or `notice`. A tool call and its result share `tool_call_id`, and `is_error` marks failed tools.
- A `compaction` event summarizes and closes a `segment`; earlier segments are history that conversation no longer has in context.
- Times are UTC in SQLite's `datetime()` format.
- Events keep their full content; `content_bytes` is its size. Read long content in pieces with `substr(content, start, length)`.

Queries must be a single `SELECT`, `WITH`, or `VALUES` statement, time out after 10 seconds, and return at most 500 rows through the tool. Run the same SQL yourself with `kodelet conversation query`.

## Configuration

`memory_recall` is off by default: in evals, agents always answered with `memory_search` and `memory_query`, which are faster and cheaper than starting a second agent. Enable it with `recall: true`. It uses the daemon's default profile unless you give it one:

```yaml
extensions:
  config:
    memory:
      recall: true
      profile:
        provider: openai
        model: gpt-6-luna
        reasoning_effort: low
```

`profile` is optional and requires `recall: true`. `provider` and `model` are required; other keys are profile settings such as `reasoning_effort`, `max_tokens`, or an `openai`, `anthropic` or `google` block. The recall agent's tools are fixed to `memory_search` and `memory_query`.

Disable any tool with `extensions.tools`, for example `memory_query: {enabled: false}`.

### Where it runs

Memory runs in the Kodelet server, beside the event log it reads, so it works in every conversation and needs installing only there. The server starts it unless you remove `memory` from [`serve.extensions`](../../docs/MANUAL.md#extensions-in-the-server).

To run it on a runner instead, for example with a server you do not manage, set this in the runner's configuration:

```yaml
extensions:
  config:
    memory:
      host: runner   # Default: daemon, or runner when profile is set.
```

With a built-in runner, the server and runner read the same file, so this one setting moves it.

## Requirements

On a runner, the extension starts a short-lived `kodelet acp` for each query, so `kodelet` must be on the runner's `PATH`, configured for the daemon, and recent enough to advertise conversation queries (`_meta.conversations.query`). `memory_recall` also needs the extension installed on the runner where the conversation runs, because the recall agent uses its tools.

## Development

From the repository root:

```bash
mise run memory-build     # bin/kodelet-extension-memory
mise run memory-install   # also copies it to ~/.local/bin (MEMORY_INSTALL_DIR overrides)
mise run memory-test
mise run memory-lint
```
