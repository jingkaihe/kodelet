# Build a web plugin

A web plugin changes Kodelet's chat page for **every user and project on a server**. Its JavaScript runs unsandboxed, with the signed-in user's privileges.

1. Run `kodelet web-plugin source`. It prints a folder with the guide and the code that you build on, for the version you have. Read `docs/web-plugins/README.md` there first, then the contract in `pkg/webui/frontend/src/plugins/api.ts`.
2. Write the plugin in its own folder.
3. Run `kodelet web-plugin check ./name`, with `--script` to do what a user would. **You aren't done until you have looked at the screenshots**, with `view_image` or whatever shows you images: text that is too large, clashing colors and overlaps aren't reported as errors.
4. Install it with `kodelet web-plugin install --trust ./name` only if the user approves, since it changes the page for everyone. Otherwise, leave it in its folder. Reload the page afterwards.

If `source` or `check` is missing its companion, install `kodelet-command-ui` next to `kodelet` from the same release. The same binary serves [project panels](panels.md) with `kodelet panel source` and `kodelet panel check`.

To find out why an installed plugin fails, run `kodelet web-plugin list`. If one breaks the page, open `/?safe-mode=1` and run `kodelet web-plugin disable name`.

## Workspace panels and runner RPC

For a view beside Terminal and Browser, use `api.registerWorkspacePanel`, not a floating window or project panel template. In a panel or slot, `const workspace = api.useWorkspace()` gives you the current selection without a backend.

To act on that runner without a model turn, bind `runnerRpc` to exact methods on a [runner extension](extensions.md#workspace-rpc). Choose who needs the result:

- **Only the UI:** Check `workspace?.runner` and use `workspace.runner.call(method, input)`. No service needed. The exported `docs/web-plugins/files/` includes both the view and a standalone companion.
- **The plugin service:** Declare both `service` and `runnerRpc` in the same manifest. Check `workspace?.service` and call `workspace.service.call(serviceMethod, input)` to grant access for **one request**. Ordinary `api.service.call` does not grant it.

In a Node service (`kodelet/service`), check `ctx.runner`, then use `ctx.runner.call(runnerMethod, input)`. Use `Promise.all` for independent calls; the SDK queues excess work under one deadline. Await dependent operations in order. The daemon binds the selected workspace; don't pass a directory or save the handle for background work. See “Call the runner from a service” in the exported guide for Node, custom stdio and HTTP.

Run `kodelet web-plugin check web-plugins/name --extension extensions/name --fixture ./sample --script ./try.js` for either path with a local companion and, if needed, a stdio service. Only pass reviewed code: it runs as you. Use `await openPanel('id')` in the script and verify real fixture data. Also try without the companion. Ask before installing either part.
