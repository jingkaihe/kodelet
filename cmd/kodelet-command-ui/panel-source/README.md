# Try a project panel

This folder is a local copy for your version of Kodelet. Start with the [panel guide](pkg/tools/panel_guide.md) and [one HTML file](reviews/panel.html). The sandbox injects the [base styles](pkg/panels/base.css) and [bridge](pkg/panels/bridge.js); don't copy them into your file.

From this folder (Chrome or Chromium required):

```sh
kodelet panel check reviews/panel.html --fixture data.json --width 360 --beside-chat --dark
kodelet panel check reviews/panel.html --fixture data.json --width 920
```

Read the JSON and open each PNG. Check an empty view too by omitting the fixture. A fixture maps collection names to arrays of `{id, data}` items. A script is the body of an async function in the panel: interact with the page, throw on failure, and return a JSON value to inspect.

## Offer the same file as a reusable template

Review [the launcher](reviews/kodelet-extension-reviews) before running it. Unlike panel HTML, extensions are native programs running as you, not sandboxed. This one uses Node.js, reads the file next to it and registers a [template](pkg/panels/template.go) on initialization.

```sh
kodelet panel check --extension ./reviews --template reviews --fixture data.json
kodelet panel check --extension ./reviews --template reviews --fixture data.json --item proof --script approve.js
```

The first command should report the new collection and only pending reviews in the sidebar. The second should open the requested review, approve it and remove it from the sidebar. Also try a non-pending ID: a filtered-out row can't be clicked. For a single self-contained executable pass its path instead of a folder. No other extension is loaded. Only explicitly allowed `--site` hosts are enabled, even if the template declares more.

Checks never publish to your project. To publish once, have the agent inspect the project's collections, try the HTML with `panel_check` and use `panel_apply`. To offer a template to multiple projects, install the directory under the runner's `.kodelet/extensions/` and reload resources. Each project gets its own copy when it adds the template; existing collections aren't overwritten. For a view beside Terminal and Browser, use `kodelet web-plugin source` instead.
