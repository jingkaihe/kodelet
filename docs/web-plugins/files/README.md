# Files

Browse and [search](#search) the selected runner's working directory before the first message, during a turn or while idle. Opening a file shows a read-only text preview. **Copy path** copies the relative path; **Insert path** inserts it at the draft selection without sending a message or attaching file contents.

## Install the two parts

Review both parts first. The web plugin runs in signed-in browsers. The companion is executable code on the runner, not a sandbox. A terminal user or admin can browse sensitive files readable by the runner account in a selected workspace. Hiding dotfiles is only a display preference.

Run the following commands from the directory containing this README, on the appropriate machines.

1. On each runner, as the runner account, install the companion globally under the exact plugin ID `kodelet@files/files`. It uses the [TypeScript SDK](../../../sdk/typescript/README.md#runner-rpc-for-web-plugins) and needs Node.js 22+ with npm on the runner's `PATH`, on Linux or macOS. Only content search needs ripgrep (`rg`). The companion checks Kodelet's packaged and managed binaries first, then `/usr/bin`, `/usr/local/bin` and `/opt/homebrew/bin`.

   ```sh
   dir="$HOME/.kodelet/plugins/kodelet@files/extensions/files"
   mkdir -p "$dir"
   install -m 755 extensions/files/kodelet-extension-files "$dir"
   cp extensions/files/files.mjs extensions/files/package.json extensions/files/package-lock.json "$dir"
   npm ci --prefix "$dir"
   ```

2. Once, from an administrator's CLI connected to the intended daemon with a bearer credential, install the web plugin. The daemon must have authenticated web access enabled. The installing machine needs Bun or Node.js with npm for the normal web plugin build.

   ```sh
   kodelet web-plugin install ./web-plugins/files
   ```

   Approve only the reviewed binding to `files.list`, `files.read` and `files.search`, version 1. In a noninteractive install, pass `--trust` only after that review. No web plugin service is involved.

Reload chat, select a connected runner supporting workspace RPC, and open **Files** in the workspace rail. If a call fails, check the exact global installation path, executable permission, Node.js on the runner's `PATH` and extension policy on that runner. A workspace-local copy does not qualify. Update both parts together; uninstalling the web plugin does not remove the runner executable.

## Browse

Expand folders on desktop or step into one folder at a time on mobile. Use the breadcrumbs to return to an ancestor. In the list, the arrow keys navigate and open or collapse entries; Home and End move to the first and last available entries. Toggle **Show hidden files** or use **Refresh files** to reload explicitly. There is no watcher. Switching views retains scroll and selection but pauses pending requests; changing workspaces clears them.

The companion lists links and special files but never follows or reads them. A link that replaces a folder while it's in use isn't followed either, except that on macOS it can expose the names in the folder it points to. It scans at most 20,000 entries per directory, including hidden entries, and returns up to 200 per page, folders first. Names that cannot round-trip through UTF-8 are omitted. Concurrent changes may shift page boundaries; refresh for a new listing.

The preview reads only regular files and shows at most 128 KiB of UTF-8 text, ending on a character boundary. A NUL byte or invalid UTF-8 in the preview marks the file as binary. HTML is displayed as text. Toggle **Wrap lines** to switch between soft wrapping and numbered source lines.

## Search

Select the magnifying glass or press `/` while Files has focus. Search runs on the runner from the workspace root, not just in expanded folders. Use either field or combine them:

| File name or glob | Text in files | Finds |
| --- | --- | --- |
| `release` | | Files with `release` anywhere in their relative path |
| `src/**/*.ts` | | TypeScript files directly under `src` or in its subfolders |
| | `config.port` | Lines containing that literal text, including the dot |
| `*.ts` | `retries:\s*\d+` | Lines setting a retry count in TypeScript files, with **Use regular expression** (`.*`) on |

Matching is case-insensitive. Globs without a slash match file names; with a slash they match workspace-relative paths. Use `*` and `?` within one component, and `**` for zero or more folders. For text, `.*` selects ripgrep's regular expressions, not JavaScript or PCRE. Each matching line appears once. Use the down arrow to focus the first result, Enter to open it and Escape to return to the results or close search. Selecting a line highlights it in the preview. On a phone, **Back to results** restores your place.

Search waits 150 ms after edits and cancels superseded requests. It skips links, special files, `.git`, `.hg`, `.svn`, `node_modules` and `__pycache__`. The hidden-files toggle applies; ignore files do not. Name searches never read file contents. For text, the companion passes only the first 128 KiB of each matching file's UTF-8 preview to `rg` on standard input. It never asks `rg` to open workspace paths and keeps no index.

Each field accepts up to 256 characters. A search returns at most 100 results. The runner bounds traversal to 50,000 entries, 48 levels and three seconds, and limits preview scanning to 64 MiB. **Partial results** means a limit was reached or an entry could not be read. Try a narrower glob or a smaller workspace.

## Verify locally

From this directory, test the pair on a temporary server with `kodelet web-plugin check web-plugins/files --extension extensions/files`. Review the executable first. Inspect the desktop and phone screenshots; for a complete interaction script see the [web plugin guide](../README.md#try-both-parts-together).

In a Kodelet checkout, `mise run files-test` runs the focused tests with Node.js, Go and the checkout's frontend dependencies. They use disposable workspaces, an isolated installation and an in-memory panel bundle, not a running server.
