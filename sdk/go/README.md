# Kodelet Go SDK

Run agent sessions and build extensions in Go. Requires Go 1.24+ on Linux or macOS; the module does not pull in Kodelet's server dependencies.

```bash
go get github.com/jingkaihe/kodelet/sdk/go
```

| Package | Purpose |
| --- | --- |
| [`agent`](agent/) | Daemon-backed sessions, streaming, steering, and inline extensions. |
| [`extension`](extension/) | Tools, commands, shortcuts, profiles, and lifecycle handlers. |
| [`extension/extensiontest`](extension/extensiontest/) | Test extensions with an in-memory host. |
| [`taskprogress`](taskprogress/) | Progress snapshots for long-running tools. |

## Writing an extension

Save as `main.go` in a Go module:

```go
package main

import (
	"context"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
)

type weatherInput struct {
	Location string `json:"location" jsonschema:"Location to fetch weather for"`
}

func main() {
	ext := extension.New(extension.Metadata{Name: "weather", Version: "0.1.0"})
	extension.RegisterTool(ext, extension.Tool[weatherInput]{
		Name:        "get_weather",
		Description: "Get the current weather for a location",
		Execute: func(ctx context.Context, in weatherInput, tc *extension.ToolContext) (extension.ToolResult, error) {
			return extension.Text("18°C, cloudy in " + in.Location), nil
		},
	})
	ext.Main()
}
```

```bash
go build -o .kodelet/extensions/weather/kodelet-extension-weather .
kodelet extension inspect weather
```

Install globally under `~/.kodelet/extensions/<name>/`, or see [extension discovery](../../docs/MANUAL.md#extension-discovery) for other locations. `ext.Main()` serves stdio and redirects stray stdout prints to stderr.

Schemas are inferred from Go types: `json` tags name fields, `omitempty`/`omitzero` make them optional, and `jsonschema` tags add descriptions. Inputs are validated before handlers run. Register everything before serving; invalid or duplicate registrations panic. Handlers run concurrently, so protect shared state.

### Web UI registrations

After registering the `tasks` tool and `review` command, pass self-contained HTML strings to the same extension:

```go
ext.RegisterToolCard(extension.ToolCard{Tool: "tasks", HTML: cardHTML})
ext.RegisterComposerButton(extension.ComposerButton{Command: "review", Title: "Review", Icon: "check"})
ext.RegisterPanelTemplate(extension.PanelTemplate{
	Name: "board", Title: "Task board", HTML: boardHTML,
	Sidebar: &extension.PanelSidebar{
		Title: "Open tasks", Collection: "tasks", Label: "name",
		Where: map[string]any{"status": "open"},
	},
})
```

See [card limits, button names and sidebar filters](../../docs/extension-design.md#tool-cards-and-composer-buttons).

### Runner RPC for web plugins

Use `extension.RegisterRPC` for a human-facing workspace operation, not a model tool. Install the extension globally as a plugin on each runner and approve the web plugin's `runnerRpc` binding for the exact extension, method names and positive contract version. There is no host option: only a dedicated runner stdio process advertises these methods, never a daemon extension, inline session or ordinary agent discovery.

```go
type countRequest struct {
	Prefix string `json:"prefix"`
}

extension.RegisterRPC(ext, extension.RPC[countRequest, int]{
	Name:    "files.count",
	Version: 1,
	Execute: func(ctx context.Context, in countRequest, rc *extension.RPCContext) (int, error) {
		entries, err := os.ReadDir(rc.CWD)
		if err != nil {
			return 0, err
		}
		count := 0
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			if strings.HasPrefix(entry.Name(), in.Prefix) {
				count++
			}
		}
		return count, nil
	},
})
```

Register before `ext.Main()` or in `OnInitialize`. The SDK validates the input and the returned JSON value against inferred schemas or explicit `InputSchema` and `OutputSchema` overrides. Invalid inputs never reach the handler; handler errors, panics and invalid outputs become generic failures. Return the value itself, not a tool result.

`RPCContext` carries canonical `CWD`, `RunnerID`, `ConversationID` (empty for drafts), `UserID`, `Roles`, `Plugin` and trusted `Config()`. Honor cancellation through `ctx`; there are no UI, host-call or agent lifecycle APIs. Treat the input as untrusted and enforce operation-specific permissions and path restrictions in the handler.

## Running agent sessions

The `agent` package requires `kodelet` on `PATH` and a configured daemon and runner. Credentials stay on the daemon; session working directories refer to the runner's machine.

```go
client := agent.NewClient(agent.ClientOptions{})
defer client.Close()

session, err := client.CreateSession(ctx, agent.SessionOptions{})
if err != nil {
	return err
}
response, err := session.RunAndWait(ctx, agent.RunOptions{Message: "Summarize README.md"})
if err != nil {
	return err
}
fmt.Println(response.Content)
```

Use `SessionOptions.Profile` to select a model profile, `Resume` to continue a conversation, and `session.Stream` or `Subscribe` for typed events. Cancelling `ctx` cancels the turn.

Pass `Extensions: []*extension.Extension{ext}` for callbacks in your process, subject to runner policy. When resuming, supply the same extensions in the same order; callbacks are not replayed after disconnects.

## Examples

Run these from `sdk/go`:

| Example | Command |
| --- | --- |
| [Installed extension](examples/weather/main.go) | `go build -o kodelet-extension-weather ./examples/weather` |
| [Single run](examples/basic-session/main.go) | `go run ./examples/basic-session "What does this repository do?"` |
| [Streaming](examples/streaming-session/main.go) | `go run ./examples/streaming-session "List the Go packages"` |
| [Inline extension and UI](examples/inline-extension-session/main.go) | `go run ./examples/inline-extension-session "Use sdk_echo to say hello"` |

Set `KODELET_BIN` to override the executable in these examples. The inline example also accepts `KODELET_SERVER`, `KODELET_RUNNER`, `KODELET_CWD`, and `KODELET_PROFILE`.

See the [Go SDK reference](../../skills/kodelet/references/go-sdk.md) for events, UI, testing, and task progress, or run `go doc github.com/jingkaihe/kodelet/sdk/go/extension` for API details.

## Development

From the repository root:

```bash
mise run sdk-go-test
mise run sdk-go-lint
KODELET_TEST_EXTENSION_SDKS=go mise run sdk-acceptance
```

The module is versioned with subdirectory tags such as `sdk/go/v0.1.0`.
