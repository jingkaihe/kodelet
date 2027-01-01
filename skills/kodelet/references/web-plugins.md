# Build a web plugin

A web plugin changes Kodelet's chat page for **every user and project on a server**. Its JavaScript runs unsandboxed, with the signed-in user's privileges.

1. Run `kodelet web-plugin source`. It prints a folder with the guide and the code that you build on, for the version you have. Read `docs/web-plugins/README.md` there first, then the contract in `pkg/webui/frontend/src/plugins/api.ts`.
2. Write the plugin in its own folder. For a view beside Terminal and Browser, or to interact with the selected runner, see [workspace panels and runner RPC](#workspace-panels-and-runner-rpc) below.
3. Run `kodelet web-plugin check ./name`, with `--script` to do what a user would. **You aren't done until you have looked at the screenshots**, with `view_image` or whatever shows you images: text that is too large, clashing colors and overlaps aren't reported as errors.
4. Install it with `kodelet web-plugin install --trust ./name` only if the user approves, since it changes the page for everyone. Otherwise, leave it in its folder. Reload the page afterwards.

If `source` or `check` is missing its companion, install `kodelet-command-web-plugin` next to `kodelet` from the same release.

To find out why an installed plugin fails, run `kodelet web-plugin list`. If one breaks the page, open `/?safe-mode=1` and run `kodelet web-plugin disable name`.

## Workspace panels and runner RPC

- **A view in the workspace rail**: use `api.registerWorkspacePanel` during activation. The host supplies desktop and phone layouts. No replacement slot, floating window or project panel template. Use the component's `insertText` on a user action to insert literal text without sending. `keepMounted` retains state while hidden; suspend work then.
- **Selected workspace**: call `api.useWorkspace()` inside a panel or slot. Displaying its directory doesn't require a companion. For runner operations use `workspace.runner.call`, not a tool, chat session, daemon service or direct HTTP. Handle a missing target or runner. Cancel superseded work and don't share results across workspace keys.
- **Runner operation**: review the complete pair under `docs/web-plugins/files/` in the exported source. Match the manifest's `runnerRpc` binding (`owner@repo/name`, version and method names) to a separate [extension](extensions.md#workspace-rpc). For an offline companion, adapt the example's executable, including its framing and handshake, and make the launcher executable. Use the runner's supplied CWD and enforce path and size limits there.

Test a pair with `kodelet web-plugin check web-plugins/name --extension extensions/name --fixture ./sample --script ./try.js`. Only pass code you've reviewed: it runs as you. In the script use `const panel = await openPanel('id')`, then click controls and wait for actual fixture data. Also test without the companion, and inspect the open panel on desktop and phone. Don't install either part on a live system without approval.
