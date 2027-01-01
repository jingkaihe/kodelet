# Files

Browse the selected runner's working directory before the first message, during a turn or while idle. Opening a file shows a read-only text preview. **Copy path** copies the relative path; **Insert path** inserts it at the draft selection without sending a message or attaching file contents.

## Install the two parts

Review both parts first. The web plugin runs in signed-in browsers. The companion is executable code on the runner, not a sandbox. A terminal user or admin can browse sensitive files readable by the runner account in a selected workspace. Hiding dotfiles is only a display preference.

Run the following commands from the directory containing this README, on the appropriate machines.

1. On each runner, as the runner account, install the companion globally under the exact plugin ID `kodelet@files/files`. It uses Python 3.9+ on Linux or macOS and `/usr/bin/env -S`. It needs no packages, build, network access or SDK.

   ```sh
   dir="$HOME/.kodelet/plugins/kodelet@files/extensions/files"
   mkdir -p "$dir"
   install -m 755 extensions/files/kodelet-extension-files "$dir/kodelet-extension-files"
   ```

2. Once, from an administrator's CLI connected to the intended daemon with a bearer credential, install the web plugin. The daemon must have authenticated web access enabled. The installing machine needs Bun or Node.js with npm for the normal web plugin build.

   ```sh
   kodelet web-plugin install ./web-plugins/files
   ```

   Approve only the reviewed binding to `files.list` and `files.read`, version 1. In a noninteractive install, pass `--trust` only after that review. No web plugin service is involved.

Reload chat, select a connected runner supporting workspace RPC, and open **Files** in the workspace rail. If a call fails, check the exact global installation path, executable permission, Python availability and extension policy on that runner. A workspace-local copy does not qualify. Update both parts together; uninstalling the web plugin does not remove the runner executable.

## Browse

Expand folders on desktop or step into one folder at a time on mobile. Use the breadcrumbs to return to an ancestor. In the list, the arrow keys navigate and open or collapse entries; Home and End move to the first and last available entries. Toggle **Show hidden files** or use **Refresh files** to reload explicitly. There is no watcher. Switching views retains scroll and selection but pauses pending requests; changing workspaces clears them.

The companion opens paths relative to pinned directory handles without following symlinks. It lists links and special files but never previews them. It scans at most 20,000 entries per directory, including hidden entries, and returns up to 200 per page, folders first. Names that cannot round-trip through UTF-8 are omitted. Concurrent changes may shift page boundaries; refresh for a new listing.

The preview reads only regular files and shows at most 128 KiB of UTF-8 text, ending on a character boundary. A NUL byte or invalid UTF-8 in the preview marks the file as binary. HTML is displayed as text. Toggle **Wrap lines** to switch between soft wrapping and numbered source lines.

## Verify locally

From this directory, test the pair on a temporary server with `kodelet web-plugin check web-plugins/files --extension extensions/files`. Review the executable first. Inspect the desktop and phone screenshots; for a complete interaction script see the [web plugin guide](../README.md#try-both-parts-together).

In a Kodelet checkout, `mise run files-test` runs the focused tests with uv, Python 3.9+, Go and the checkout's frontend dependencies. They use disposable workspaces, an isolated installation and an in-memory panel bundle, not a running server.
