# Project panels

For a page over shared project data, call `panel_get({})` first. It gives you the current HTML guide, existing panels and available templates. For a view beside Terminal and Browser that follows the selected runner, build a [workspace panel](web-plugins.md#workspace-panels-and-runner-rpc) instead.

## Fit the Web UI

For either kind, use the `kodelet-panel` defaults in the `panel_get` guide as a starting point. Keep the chat view compact and match its font, controls and theme. Design the standalone page too: give it a clear heading, a meaningful visual summary and a distinctive accent from the theme. Use `html[data-kodelet-standalone]` to adapt the same file. Make long values wrap and preserve room for the content on phones.

Compare the page to a sample chat with `panel_check({path, width: 360, dark: true, beside_chat: true})`, then try a wide light page. Check the type scale, spacing, contrast, focus and empty state, not just whether the page fits. The sample never reads a real chat.

## Publish in one project

1. Inspect the collections with `project_data_describe`. Reuse what exists. If a template fits, use `panel_apply` with its template ID.
2. Otherwise write one self-contained HTML file following the guide. To edit a panel, use `panel_get` with its name and a new file path, and keep the returned version.
3. Use `panel_check` with a script to try the controls. Look at narrow and wide screenshots, including a dark theme. The check uses a copy of the data. Publish with `panel_apply` in a separate call, passing the version for an edit.

## Offer a template to many projects

Build a **runner extension**, not a web plugin. Each project gets a copy of the sandboxed HTML when it adds the template. Updating or removing the extension doesn't change those copies. Don't install or publish just to test.

- Register the template with [TypeScript](sdk.md#panel-templates) or [Go](go-sdk.md). For a self-contained executable without an SDK, name it `kodelet-extension-<name>` and answer `extension.initialize` with the JSON-RPC result `{name, panelTemplates: [template]}`. Read and write `Content-Length: <UTF-8 byte count>\r\n\r\n` followed by the JSON body, echo the request ID, ignore notifications and log only to stderr. Keep reading until EOF.
- A template has `name` (lowercase letters, digits and dashes), `title`, `html` (the page itself, not a path), and optional `description`, `icon`, `sites`, `collections` and `sidebar`. Declare each collection as `{name, description, schema}` with a JSON Schema. Missing collections are created on addition; existing definitions and items stay as they are. Handle both empty and older data.
- To list items under the project, set `sidebar: {title, collection, label, where}`. The label is a top-level field name. The optional filter matches fields by equality. Use `await kodelet.linkedItem()` to get the clicked item's ID, or null on a normal open.
- Test registration by sending an initialization request to the executable. Try the returned HTML with `panel_check` when the project has the collections it needs. This checks the page, not template discovery or sidebar links. Test those in a disposable project, not by adding test data to the user's project.
