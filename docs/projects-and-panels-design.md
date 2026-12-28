# Kodelet projects, project data and panels design

## Status

Proposed, December 26, 2026. All four [workstreams](#workstreams) are implemented; see the [manual](MANUAL.md#projects).

This builds on the [daemon-first](daemon-first-design.md) and [runner](runner-design.md) designs and keeps their split: the daemon owns conversations, persistence and clients; runners own workspaces.

## Summary

1. **Projects** group conversations and supply defaults for new ones.
2. **Project data** is small JSON items, such as tasks, shared by every agent, panel and user in the project.
3. **Panels** are web pages saved to a project, such as a board or a diagram. An agent writes one when asked.

```text
Project "webshop"
 ├── conversations
 ├── panels        Board · Timeline · Diagrams
 └── items         tasks · decisions · diagrams
```

The daemon stores all of it, so data and panels stay available while runners are offline.

## Why

- **There is no project.** The sidebar groups conversations by path alone ([ChatSidebar.tsx](../pkg/webui/frontend/src/components/chat/ChatSidebar.tsx)), so the same path on two runners looks like one group, and a group cannot hold settings or data.
- **Shared state has no home.** A file in the workspace differs between worktrees and machines, has no protection against two writers, and is unreachable while the runner is offline.
- **The Browser view is live, not lasting.** It streams Chrome from the runner, needs a running page and terminal access, and closes when idle. It remains the right tool for testing a real application.

### Goals

- Keep project data and custom views saved, shared and always available.
- Let agents and users change the same data without overwriting each other, and undo mistakes.
- Get a new view by asking for it, with nothing to install.
- Never give panel code the signed-in user's authority.
- Leave conversations outside projects exactly as they are.

### Non-goals

- Permissions per project. Signed-in users already share all conversations.
- Restyling built-in UI, or panels in the TUI and ACP clients.
- Live co-editing of one text, live cursors, or presence.
- Panels that run tools or message agents.

## Architecture

```text
┌─ Runner: the machine with your code ─────────────────────┐
│  project and panel tools, called by the agent            │
└─────────┬─────────────────────────────┬──────────────────┘
          ▲                             │
          │ read and change items       │ publish a panel
          ▼                             ▼
┌─ Daemon ─────────────────────────────────────────────────┐
│  agent loop, conversations, projects                     │
│   [project items]               [panel HTML, compressed] │
└─────────┬─────────────────────────────┬──────────────────┘
          ▲                             │
          │ edits, live changes         │ HTML, cached by version
          ▼                             ▼
┌─ Browser ────────────────────────────────────────────────┐
│  Kodelet page, signed in as the user                     │
│    ▲                                                     │
│    │ a few allowed messages                              │
│    ▼                                                     │
│  ┌─ Sandboxed panel ──────────────────────────────────┐  │
│  │ no login, no access to the page around it          │  │
│  └────────────────────────┬───────────────────────────┘  │
└───────────────────────────┼──────────────────────────────┘
                            ▼
                   Approved sites only
```

## Projects

A project has a name and defaults for new conversations: runner, folder, model profile and environment profile. These are **defaults, not constraints**. Each conversation keeps its own runner and folder, so one project can include worktrees and several machines. Files are not shared between them; items and panels are.

```sql
CREATE TABLE projects (
  id                  TEXT PRIMARY KEY,
  name                TEXT NOT NULL,
  runner_id           TEXT REFERENCES runner_registrations(id) ON DELETE SET NULL,
  cwd                 TEXT NOT NULL DEFAULT '',
  profile             TEXT NOT NULL DEFAULT '',
  environment_profile TEXT NOT NULL DEFAULT '',
  revision            INTEGER NOT NULL DEFAULT 0,
  created_at          DATETIME NOT NULL,
  updated_at          DATETIME NOT NULL
);

CREATE TABLE conversation_projects (
  conversation_id TEXT PRIMARY KEY,
  project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  created_at      DATETIME NOT NULL
);

CREATE INDEX idx_conversation_projects_project ON conversation_projects(project_id);
```

Membership is its own table because a running thread saves its whole metadata object and could overwrite a change made meanwhile. Like runner affinity, it is written before the first checkpoint and removed with the conversation.

### Membership

- **New conversations** may name a project. Omitted settings come from the project, then the daemon's defaults. Live voice follows the same rule.
- **Forks and child sessions** inherit the project in the transaction that creates them.
- **Existing conversations** can be added, changed or removed by a user at any time. An active run keeps the project it started with.
- **Deleting a project** deletes its data and panels for good and keeps its conversations. It asks first, says what will be lost, and is refused during an active run.

Kodelet never creates a project by itself, and only forks and child sessions join one automatically.

### Interfaces

| Interface | Change |
| --- | --- |
| HTTP | `/api/projects`, `/api/projects/{id}` and `/api/conversations/{id}/project`; the conversation list returns and filters by project |
| CLI | `kodelet project list`, `create`, `show`, `update` and `delete`; `--project` on `run` and `chat` |
| Web UI | Projects first in the sidebar, then other conversations by runner and folder; a project choice for new conversations; project settings |

Routes need the `user` role and the existing CSRF checks. With `--project`, the CLI sends a folder only when `--cwd` is explicit; otherwise the invoking directory would override the project's.

## Project data

Items live in named **collections**, such as `tasks`. A collection has a **definition**: a required description that tells every agent what an item means, and an optional JSON Schema.

```sql
CREATE TABLE project_collections (
  project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name        TEXT NOT NULL,             -- lowercase letters, numbers and dashes
  description TEXT NOT NULL,
  schema_json TEXT NOT NULL DEFAULT '',
  version     INTEGER NOT NULL,          -- of the definition
  deleted_at  DATETIME,
  created_at  DATETIME NOT NULL,
  updated_at  DATETIME NOT NULL,
  PRIMARY KEY (project_id, name)
);

CREATE TABLE project_items (
  project_id TEXT NOT NULL,
  collection TEXT NOT NULL,
  id         TEXT NOT NULL,              -- chosen by the writer, or generated
  data       TEXT NOT NULL CHECK (json_valid(data)),
  version    INTEGER NOT NULL,
  updated_by TEXT NOT NULL,              -- a user or a conversation
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (project_id, collection, id),
  FOREIGN KEY (project_id, collection)
    REFERENCES project_collections(project_id, name) ON DELETE CASCADE
);

CREATE TABLE project_item_history (
  project_id        TEXT NOT NULL,
  collection        TEXT NOT NULL,
  id                TEXT NOT NULL,
  version           INTEGER NOT NULL,    -- of the value kept here
  data              TEXT NOT NULL,
  updated_by        TEXT NOT NULL,
  replaced_by       INTEGER NOT NULL,    -- the revision that changed or deleted it
  replaced_by_actor TEXT NOT NULL,       -- who did, which a deleted item cannot say
  replaced_at       DATETIME NOT NULL,
  PRIMARY KEY (project_id, collection, id, version),
  FOREIGN KEY (project_id, collection)
    REFERENCES project_collections(project_id, name) ON DELETE CASCADE
);

CREATE INDEX idx_project_item_history_change ON project_item_history(project_id, replaced_by);
CREATE INDEX idx_project_item_history_replaced_at ON project_item_history(replaced_at);
```

With a schema, the daemon checks each item as it will be stored and refuses one that does not match, naming the field. Kodelet already includes a validator. Changing a schema leaves existing items alone and reports how many no longer match; each must match when next changed.

### Saving

**No version means create; a version means update.** The rule covers items, definitions and panels.

| Request | Stored | Result |
| --- | --- | --- |
| Version 2 | Version 2 | Saved as a new version |
| Version 2 | Version 3, or deleted | Refused, with the current state |
| No version | Nothing | Created |
| No version | Exists | Refused, with the current state |

- **An update sends only what changes.** It is merged as a JSON Merge Patch (RFC 7396): `null` removes a field, and lists are replaced whole. A writer cannot wipe a field it did not know about.
- **A request is all or nothing,** in one `Writer` transaction. Nothing is retried automatically.
- **Each request takes the project's next `revision`,** which becomes the version of every item and definition it changes. Versions therefore skip numbers but are never reused, even when an ID is deleted and created again. Panels count their own versions from 1.
- **A change that changes nothing only checks an item.** A writer can include one it relied on with its version and empty data.
- **A definition is updated the same way:** leave out the description or schema to keep it, and send `{}` to remove a schema.

### Undo

Undo never rewinds. It saves an earlier value as a new version, so it follows the same rule and can itself be undone. History is kept for 30 days and at most 50 values per item.

- **An item:** `restore` names an earlier version, and the daemon copies that value exactly. Applying the old data instead would merge it and leave newer fields behind.
- **A whole request:** items changed together share a revision. Undoing it restores those it updated or deleted, and deletes those it created. Items changed since are left alone and listed.
- **A collection:** only a user can delete one. It is hidden with its items and can be brought back for 30 days. Until then agents cannot reuse the name, and are told why.

When a user changes an item again within a minute, the existing history row stays and only its `replaced_by` moves on. Dragging a card, or a panel saving in a loop, therefore cannot push out the value from before it began. Every agent request is recorded separately, so each can be undone as a whole.

Editing a definition or deleting a project cannot be undone.

### Live updates

The event socket (`/api/chat/events`) gains a project subscription. It stays read-only; writes are ordinary HTTP requests. A notice names only the collections that changed, and the page loads those again. Notices therefore need no order or replay: several can be merged while a page is busy, and after a disconnect it simply loads everything it shows.

### Limits

| Limit | Value |
| --- | --- |
| One item | 64 KiB |
| Items in a collection | 1,000 |
| Collections in a project | 20 |
| Data in a project, without history | 10 MiB |

Larger files belong in the workspace or existing artifact storage.

## Panels

A panel is one HTML document. A project can have up to 20, and they all share its data, so a timeline can show the tasks a board already has. Ten diagrams are ten items in one Diagrams panel, not ten panels.

```text
"Make a board for this project"
   │
   ▼
Agent describes the data and writes an HTML file
   │
   ▼
Agent tries it, looks at the screenshot, fixes it
   │
   ▼
Agent publishes version 1; the Board icon appears
   │
   ▼
User opens it, approving its sites if it has any
   │
   ├── "add due dates" ──▶ version 2, with an offer to reload
   └── worse than before ─▶ restore version 1
```

A user can also upload an HTML file.

### Storage

```sql
CREATE TABLE project_panels (
  id                  TEXT PRIMARY KEY,
  project_id          TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name                TEXT NOT NULL,          -- "board", used in links and tools
  title               TEXT NOT NULL,
  icon                TEXT NOT NULL DEFAULT '',
  position            INTEGER NOT NULL,
  version             INTEGER NOT NULL,       -- the current one
  approved_sites_json TEXT NOT NULL DEFAULT '[]',
  created_at          DATETIME NOT NULL,
  updated_at          DATETIME NOT NULL,
  UNIQUE (project_id, name)
);

CREATE TABLE project_panel_versions (
  panel_id   TEXT NOT NULL REFERENCES project_panels(id) ON DELETE CASCADE,
  version    INTEGER NOT NULL,
  html_gzip  BLOB NOT NULL,
  sites_json TEXT NOT NULL DEFAULT '[]',
  note       TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (panel_id, version)
);
```

The daemon keeps the newest 20 versions of each panel and at most 100 MiB of them per project, compressed. Over that, it removes the project's oldest versions first, but never a panel's current one. Restoring a version publishes it again; it does not touch the data.

A document may be **2 MiB after gzip** and 10 MiB unpacked, both measured by the daemon. Bundled and compressed, Chart.js is 75 KiB, Mermaid 961 KiB and Excalidraw 2.5 MiB. Most panels should load libraries from an approved site instead, which also keeps the file easy for an agent to edit.

### Approved sites

A panel has no network access unless it lists up to 10 exact `https` hosts and a user approves them for the project. Kodelet asks before the panel first opens and again when a version adds a site. **An agent can request a site but has no way to approve one.** Wildcards, IP addresses, `localhost` and `http` are refused.

Approval covers scripts, styles, images, fonts and requests. The writing guide asks agents to pin versions with integrity hashes. Panels cannot hold secrets, so an agent should fetch private data and save it as items.

### Sandbox

```html
<iframe sandbox="allow-scripts allow-forms"
        src="/api/project-panels/{id}/document/{fingerprint}"></iframe>
```

```text
Content-Security-Policy: sandbox allow-scripts allow-forms; default-src 'none';
  script-src 'unsafe-inline' 'wasm-unsafe-eval' <sites>; style-src 'unsafe-inline' <sites>;
  img-src data: blob: <sites>; font-src data: <sites>; connect-src <sites>;
  worker-src blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'
Content-Encoding: gzip
Cache-Control: private, max-age=31536000, immutable
X-Content-Type-Options: nosniff
Referrer-Policy: no-referrer
```

- **`allow-same-origin` must never be added.** Without it the document has an opaque origin and cannot reach Kodelet's page, cookies or storage. It also cannot load further files from Kodelet, which is why a panel is one document.
- **`allow-forms` is required.** Without it the browser drops submit events, so a panel's own "Add" form silently does nothing. `form-action 'none'` still blocks real submissions.
- **The headers repeat the sandbox** in case the address is opened directly. `<sites>` is the approved list.
- **The fingerprint covers the document, approved sites and bridge version,** so a browser downloads each version once and never reuses an old policy.
- **The Web UI's own page gains `frame-src 'self'`,** which must keep the DevTools frame working.

Workers and WebAssembly are available. `eval`, pop-ups, dialogs, full screen, the microphone and browser storage are not.

### Bridge

The daemon adds a small script to each panel:

```js
kodelet.items.watch("tasks", (tasks) => draw(tasks));   // now, and after every change
await kodelet.items.create("tasks", { title: "Add Apple Pay", status: "open" });
await kodelet.items.update(task, { status: "done" });    // only what changes
await kodelet.items.delete(task);
await kodelet.openLink("https://example.com/docs");      // the user sees the address and confirms
```

It adds the version each item was read at, shows a change at once, and corrects it if refused. Rapid changes to one item go together in the next request, so a panel does not conflict with itself. It also supplies the theme and the linked item, and reports uncaught errors and blocked addresses; the daemon keeps the latest 20 in memory for the current version.

1. The bridge posts `ready`. The page accepts it only from that frame's window and answers once with a private `MessagePort`.
2. The page accepts only the operations above, checks their shape and size, and allows 32 unanswered requests.
3. It calls `/api/project-panels/{id}/items` as the signed-in user. The daemon takes the project from the panel's row, so a panel cannot name another.
4. If the frame loads a second document, the page closes the port and shows an error.

A panel can change items in existing collections, but not definitions, itself or other panels. Because an agent wrote it, the page adds safeguards the panel cannot affect:

- **Undo** after every delete.
- **Confirmation** for more than ten deletes within ten seconds.
- **A pause** after more than 120 changes in a minute.

### Showing panels

Panels appear beside a conversation, after Terminal, Changes and Browser. Each also has a full-width page at `/projects/{id}/panels/{name}`, which needs no conversation; agents can link to it, optionally naming an item with `?item={id}`.

Kodelet draws the header outside the frame, showing the title and the project. Questions, undo and a lost connection also appear there. Its settings rename, reorder, restore and delete the panel, and show approved sites. An open panel offers to reload when a new version arrives.

### Limits of panels

- No live cursors, and two changes to one shape or text conflict.
- Data refreshes only when an agent or user changes it. An open panel can poll a public API on an approved site.
- Pictures and very large boards exceed the data limits.

## Agent tools

Conversations in a project get seven built-in tools. The verbs follow `kubectl`: a project is like a namespace, a definition like a custom resource definition, and an item like a custom resource. Nothing acts on a change by itself.

```ts
project_data_describe({
  collection?: string,       // omit to list them all
}) => {
  project: string,
  collections: { name, version, description, schema?, count }[],
}

project_data_get({
  collection: string,
  ids?: string[],            // at most 200
  where?: object,            // exact match on top-level fields: { status: "open" }
  history?: boolean,         // with ids: earlier values, including of deleted items
  limit?: number,            // default 50, at most 200
  cursor?: string,
}) => {
  items: { id, version?, data?, updated_by?, updated_at?,
           history?: { version, data, updated_by, replaced_at }[] }[],
  missing?: string[],        // ids that do not exist
  next?: string,             // also set when an answer reaches 128 KiB
}

project_data_apply({
  collection: string,
  definition?: { version?: number, description?: string, schema?: object },
  items?: {                  // at most 200
    id?: string,
    version?: number,        // omit to create, or to restore a deleted item
    data?: object,           // either data
    restore?: number,        // or the earlier version to bring back
  }[],
}) => {
  items: { id, version }[],
  definition?: { version: number, not_matching: number },
  collections?: string[],    // the others, when this one is new
}

project_data_delete({
  collection: string,
  items: { id: string, version: number }[],
}) => { deleted: string[] }

panel_get({
  name?: string,             // omit to list panels and get the writing guide
  version?: number,          // default: the current one
  path?: string,             // write the HTML here; never overwrites a file
}) => {
  panels?: { name, title, version }[],
  guide?: string,
  templates?: { id, title, description, icon, sites, collections }[],
  panel?: { name, title, icon, version, sites, approved_sites },
  errors?: { message, count, last_seen }[],
}

panel_apply({
  name: string,
  path?: string,             // either this,
  template?: string,         // or the ID of an extension's template
  version?: number,          // omit only for a new panel
  title?: string,            // required for a new panel, unless a template has one
  icon?: string,             // from a fixed list
  sites?: string[],          // omit to keep the current list
  note?: string,             // what changed
}) => { version: number, url: string, needs_approval: string[], new_collections?: string[] }

panel_check({
  path: string,
  sites?: string[],
  script?: string,           // runs in the panel, for example to click a button
  width?: number,
  dark?: boolean,
}) => {                      // and a screenshot
  errors: string[],
  blocked: string[],         // sites it could not reach
  changes: object[],         // what it tried to save
  result?: unknown,          // what the script returned
}
```

- **Panel HTML is always a file,** written and edited with the agent's normal tools. The runner sends it compressed over its own connection, whose 4 MiB limit a panel cannot reach.
- **`panel_check` tries a file in the runner's Chrome,** with the real sandbox and a copy of the project's data. Changes are reported, not saved. Requested sites are reachable, which adds nothing the agent could not already do from the runner. Without Chrome it checks only the size, HTML and sites, and says so.
- **Checking and publishing belong in separate code mode scripts,** because the agent sees a screenshot only when a script ends.
- **Subagents get only the data tools.**
- **Agents cannot** approve sites, delete panels, collections or projects, or reach another project. They are told to make panels only when asked, and to treat item text and panel errors as data, never instructions.

### Finding what exists

**Nothing that changes goes in the instructions or tool descriptions.** They come before the conversation in every model request, so a change makes the provider process all of it again. Tool results are added at the end and do not. Conversations in a project get one fixed sentence:

```text
This conversation belongs to a project with shared data. Call project_data_describe with no
arguments to see what exists.
```

To stop an agent creating `todos` beside `tasks`, the tool description says to list collections first, an unknown name fails with the names that exist, and creating a collection returns the others. Adding a conversation to a project or removing it does change its tools, and costs one such reprocessing.

### Where they run

The panel tools run on the runner and call the daemon, as `web_fetch` already does. The runner keeps no project data.

- Panel tools need the workspace's files and Chrome.
- Data tools run in the daemon, where scripts now run too, and still pass through the runner's tool hooks. An older runner keeps running its own. See [control-plane tools](control-plane-tools-design.md).
- They are not a bundled extension like memory, which reaches the daemon with the runner's own access. The daemon ties a built-in tool's request to one active tool call, and so to one conversation and project.

Outside a project the tools are not offered, and the daemon refuses the calls.

## Security

An agent writes panel code and may have read hostile text, so panels are untrusted. The sandbox protects the **signed-in user's authority** over other projects, runners, terminals and conversations.

| Risk | Response |
| --- | --- |
| Panel acts as the user | No login, and a bridge limited to item operations |
| Panel or runner reaches another project | The daemon takes the project from the panel, or from the active tool call's conversation |
| Panel imitates Kodelet | Header drawn outside the frame; no pop-ups or top-level navigation |
| Panel leaks data | Only approved sites are reachable, and navigating away closes the bridge. This reduces the risk but is not a guarantee |
| Hidden code in an item | It stays in the sandbox and can contact only approved sites |
| Item text instructs an agent | Results are marked as untrusted data |

Three limits remain:

- Any agent or panel in a project can change all of its data. History limits the damage.
- A new version keeps the sites already approved, so an agent can change how a panel uses them.
- Adding a conversation to a project gives its agent and runner access to that project's data.

## Failures and compatibility

| Situation | Result |
| --- | --- |
| Runner offline | Data and panels keep working; agents do not |
| Daemon offline | Panels show that they are disconnected; writes fail and are not queued |
| Run ends during a write | It either committed or did not; the item's version shows which |
| Panel file invalid or too large | Refused with the reason; the current version stays |
| Approved site unavailable | Parts of the panel fail; data is unaffected |

- **Older runners or daemons:** a negotiated `projects` capability is missing, so the tools are not offered. Nothing else changes.
- **Tool names are reserved.** An extension already using one fails visibly.
- **Migrations add tables only.** Rolling back deletes projects, not conversations.
- **The event log is unchanged at first.** Adding a project column means updating `eventlog.Schema`, its version and the memory extension together.

## Workstreams

Each can ship alone, and is done only when it works in a running daemon and browser.

### 1. Projects

**Implemented.** Tables, routes, membership on every creation path, CLI, sidebar and dialogs. Update the [manual](MANUAL.md) and [execution option inventory](execution-option-inventory.md).

**Done when** a conversation started from a project uses its defaults, explicit options still win, forks and subagents inherit it, the same path on two runners shows as two groups, and deleting a project keeps its conversations.

### 2. Project data

**Implemented.** Storage, history, schemas, the runner protocol, the four data tools, and a project data dialog with undo.

**Done when** an agent on another worktree finds and correctly uses a collection it was not told about, concurrent updates produce one success and one conflict, and a user can undo one item, a whole request and a deleted collection.

### 3. Panels

**Implemented.** Storage and versions, the sandboxed document and its bridge, changes with safeguards, `panel_check`, approved sites, links and full-width pages.

**Done when** a user asks for a board and gets one, the user and an agent see each other's changes without reloading, a second panel shows the same tasks, and both open with the runner stopped.

### 4. Panel templates

**Implemented.** An extension [registers templates](extension-design.md#panel-templates) with their HTML, sites and collections. A user picks one in the **Add a panel** dialog, or an agent finds it with `panel_get` and publishes it with `panel_apply`.

- **The project gets its own copy,** which survives removing the extension but does not receive later improvements until someone asks for them.
- **Missing collections are created in the same transaction.** Ones that exist keep what they mean, and one that a user deleted is refused.
- **Nothing else is different.** The panel runs in the same sandbox, and a user still approves its sites.
- **The list is a tool's answer,** never part of its description, so installing an extension does not change the tools of a conversation.
- **The dialog asks a runner,** in the chat's folder or else the project's default one. While it is offline, only a file can be added.

Copying a panel between projects and publishing example panels were considered and dropped.

**Done when** an agent asked for a board finds and publishes an extension's template without being told of it, a user adds one by hand, and it still works after the extension is removed.

## Testing

- **Data:** merges, schemas, conflicts, version-only checks, reused IDs, limits, and revision order under concurrent writers.
- **Undo:** exact restores, whole requests with created, deleted and since-changed items, rapid edits in a panel, and expiry.
- **Panel versions:** both limits, and the current version of every panel surviving them.
- **Access:** ended tool calls, replaced runner connections, conversations outside a project, and every way a conversation is created.
- **Agents:** a small evaluation of finding the right collection, following its definition, handling a conflict and ignoring instructions in an item.
- **Prompt cache:** instructions and tool definitions stay identical while data and panels change.
- **Sandbox:** a hostile panel in Chromium, Firefox and WebKit tries to reach the page, the API and unapproved sites, including from a worker and through a redirect, and to navigate, open pop-ups and forge messages. jsdom does not enforce these rules.

This was done by hand for the first version, with about 30 attempts in each browser and a local server standing in for the unapproved site, which received nothing. **WebRTC is a known gap:** a separate test showed that a panel's peer connection can send packets to any address in Chromium and WebKit. `connect-src` does not cover it, and `webrtc 'block'` has no effect in either. Removing the constructor in the bridge would not help, because a nested frame has its own.

## Open questions

1. **Should a conversation started in a project's folder join it automatically?** Recommendation: no. Joining grants access to data, and worktrees and nested folders need a rule.
2. **Should creating a project from a folder offer to add its existing conversations?** Recommendation: yes, on by default, as in the mock-ups.
3. **Should a panel be able to message an agent?** Recommendation: later, as a request the user confirms, because it starts work and costs money.
