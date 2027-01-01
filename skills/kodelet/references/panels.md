# Project panels

For one project's page, call `panel_get({})` first for the current HTML guide, existing panels and templates. For a reusable extension or when working outside a project, run `kodelet panel source` and read the printed folder's README and `pkg/tools/panel_guide.md`. It includes a working example, the bridge and the injected CSS. For a view beside Terminal and Browser that follows the selected runner, build a [workspace panel](web-plugins.md#workspace-panels-and-runner-rpc) instead.

## Fit the Web UI

Start with the guide's `kodelet-panel` example. **Skip headings by default:** Kodelet already shows the title in both views. Lead with a useful action or the selected item. When a live value helps, use `<div class="panel-summary"><strong>3</strong> due today</div>` and recompute it from the watch callback. Put an optional labelled `<progress>` inside that line. Let the defaults do the work: quiet metadata beside chat, stronger emphasis on its own page.

Compare the panel to the surrounding chat, not a standalone dashboard. Match the small regular type and compact controls. Use neutral surfaces and fine separators rather than stacking cards. Keep repeated actions understated. Scope larger type, roomy spacing and extra decoration to `html[data-kodelet-standalone]`.

Align values for comparison. Keep short lists to a readable measure, but let a board or chart use the available width. Wrap long labels and stack content on a phone. Label controls and give the empty state an obvious next step.

**Match the interface, not every colour.** Use theme variables for the canvas, text, separators, controls and focus. The accent is not a limit on the content palette. When restyling, first identify what the existing colours tell the reader. Keep useful distinctions and familiar meanings, such as a transit line's colour or a warning, even in the compact view.

Preserve what the colour means, not how much space it takes up. In a list or grid, a small mark beside a muted label often works better than a bright tile. Keep values aligned. On a map or diagram the coloured region itself may be the point. Tune lightness and saturation for the surrounding theme.

Use distinct hues for categories and a light-to-dark scale for magnitude. If the hue itself carries no meaning, as in a single series of bars, start with the theme accent. Check each mark against its background or track in both themes; aim for at least 3:1 contrast. Pair colour with a label, symbol or shape.

Compare the page to a sample chat with `panel_check({path, width: 360, dark: true, beside_chat: true})`, then try a wide light page. In both themes, can you spot the different groups or states at a glance and still identify them without colour? Check type, spacing, contrast, focus and empty states too. The sample never reads a real chat.

## Publish in one project

1. Inspect the collections with `project_data_describe`. Reuse what exists. If a template fits, use `panel_apply` with its template ID.
2. Otherwise write one self-contained HTML file following the guide. To edit a panel, use `panel_get` with its name and a new file path, and keep the returned version.
3. Use `panel_check` with a script to try the controls. Look at narrow and wide screenshots, including a dark theme. The check uses a copy of the data. Publish with `panel_apply` in a separate call, passing the version for an edit.

## Offer a template to many projects

Build a **runner extension**, not a web plugin. Each project gets a copy of the sandboxed HTML when it adds the template. Updating or removing the extension doesn't change those copies. Don't install or publish just to test.

- Register the template with [TypeScript](sdk.md#panel-templates) or [Go](go-sdk.md). For a self-contained executable without an SDK, name it `kodelet-extension-<name>` and answer `extension.initialize` with the JSON-RPC result `{name, panelTemplates: [template]}`. Read and write `Content-Length: <UTF-8 byte count>\r\n\r\n` followed by the JSON body, echo the request ID, ignore notifications and log only to stderr. Keep reading until EOF.
- A template has `name` (lowercase letters, digits and dashes), `title`, `html` (the page itself, not a path), and optional `description`, `icon`, `sites`, `collections` and `sidebar`. Declare each collection as `{name, description, schema}` with a JSON Schema. Missing collections are created on addition; existing definitions and items stay as they are. Handle both empty and older data.
- To list items under the project, set `sidebar: {title, collection, label, where}`. The label is a top-level field name. The optional filter matches fields by equality. Use `await kodelet.linkedItem()` to get the clicked item's ID, or null on a normal open.
- Use `kodelet panel check --extension` on the actual deliverable, not just its extracted HTML. It discovers the template, creates collections in a disposable project and reports the filtered sidebar. No manual initialization request or changes to the user's project are needed. Only run trusted code you have reviewed; extensions run as you.

## Check locally

```sh
kodelet panel check ./page.html --width 360 --dark --beside-chat
kodelet panel check --extension ./kodelet-extension-reviews --template reviews
kodelet panel check --extension ./kodelet-extension-reviews --template reviews --fixture data.json --item proof --script approve.js --width 920
```

Pass a self-contained executable or the folder containing one launcher and its dependencies. Try empty and populated views. A fixture maps collections to arrays, e.g. `{"reviews":[{"id":"proof","data":{"title":"Proofread","status":"pending"}}]}`. Include a row that should be filtered out. With a sidebar, `--item` must name a visible row; check the panel actually selects it. The script is an async function body in the frame. Exercise an edit and inspect `result`, `changes`, `sidebar` and `sidebar_after`. View the PNG at `screenshot` in each report. For live project data use `panel_check` instead; it also accepts `item`.

If the CLI is missing its companion, install `kodelet-command-ui` next to `kodelet` from the same release.
