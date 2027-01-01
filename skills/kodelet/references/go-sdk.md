# Go SDK

The Go SDK is the module `github.com/jingkaihe/kodelet/sdk/go` (Go 1.24+, Linux and macOS). It mirrors the TypeScript SDK in idiomatic Go:

- `agent` — daemon-backed sessions through `kodelet acp`, typed events, steering, and inline extensions.
- `extension` — tools, commands, shortcuts, model profiles, and lifecycle events served over stdio or an SDK session.
- `extension/extensiontest` — an in-memory host for unit tests.
- `taskprogress` — bounded `data.taskRun` progress snapshots.

```bash
go get github.com/jingkaihe/kodelet/sdk/go
```

## Installed extensions

Build the program as `kodelet-extension-<name>` in an extension root, for example `.kodelet/extensions/weather/kodelet-extension-weather`:

```go
type weatherInput struct {
	Location string `json:"location" jsonschema:"Location to fetch weather for"`
	Units    string `json:"units,omitempty"`
}

func main() {
	ext := extension.New(extension.Metadata{Name: "weather", Version: "0.1.0"})
	extension.RegisterTool(ext, extension.Tool[weatherInput]{
		Name:        "get_weather",
		Description: "Get the current weather for a location",
		Timeout:     30 * time.Second, // extension.NoTimeout disables the host timeout
		Execute: func(ctx context.Context, in weatherInput, tc *extension.ToolContext) (extension.ToolResult, error) {
			_ = tc.Update(ctx, "Contacting the weather service", nil)
			return extension.ToolResult{
				Content:           "18°C, cloudy",
				StructuredContent: map[string]any{"temperature": 18},
				Data:              map[string]any{"presentation": extension.Presentation{Summary: "Weather for " + in.Location}},
			}, nil
		},
	})
	ext.Main() // serves stdio; os.Stdout is redirected to stderr while serving
}
```

Schemas come from Go types: JSON field names, required unless `omitempty`/`omitzero`, `jsonschema` tags for descriptions, and no unknown properties. Input is validated before `Execute`. `Tool.InputSchema` advertises a raw schema without validation; `map[string]any`, `json.RawMessage`, and `any` accept any object. Registration functions panic on invalid or duplicate registrations. Handlers run concurrently.

Other registrations:

```go
extension.RegisterCommand(ext, extension.Command[map[string]any]{
	Name: "weather", Description: "Weather briefing",
	Execute: func(ctx context.Context, _ map[string]any, cc *extension.CommandContext) (extension.CommandResult, error) {
		return extension.RunAgent("Brief me on the weather in " + strings.Join(cc.Invocation.Args, " ")), nil
	},
})
ext.RegisterShortcut("ctrl+g", extension.Shortcut{Description: "Greet", Handler: func(ctx context.Context, sc *extension.ShortcutContext) (extension.ShortcutResult, error) {
	return extension.Submit("hello"), nil
}})
profile := ext.RegisterProfile(extension.ProfileRegistration{Name: "code-search", Provider: "openai", Model: "gpt-5", Hidden: true, Settings: map[string]any{"max_tokens": 512}})
ext.RegisterPanelTemplate(extension.PanelTemplate{ // users and agents add it to projects
	Name: "board", Title: "Task board", Description: "Tasks in columns by status.", Icon: "board",
	HTML: boardHTML, // a string, for example from a file with go:embed
	Collections: []extension.PanelCollection{{Name: "tasks", Description: "One item is one piece of work.", Schema: map[string]any{
		"type": "object", "required": []string{"title"}, "properties": map[string]any{"title": map[string]any{"type": "string"}},
	}}},
})
extension.On(ext, extension.EventAgentInit, func(ctx context.Context, ev extension.AgentInitEvent, ec *extension.EventContext) (extension.EventResult, error) {
	return extension.EventResult{SystemPrompt: &extension.SystemPromptPatch{Append: extension.Ptr("Be concise.")}}, nil
}, extension.WithPriority(10))
```

To register from the extension's `extensions.config` entry, use `OnInitialize`. Its hooks run once, at the first initialization, before the extension declares its registrations; an error fails initialization:

```go
ext.OnInitialize(func(ctx context.Context, params extension.InitializeParams) error {
	if model, ok := params.Extension.Config["model"].(string); ok {
		ext.RegisterProfile(extension.ProfileRegistration{Name: "weather-fast", Provider: "openai", Model: model, Hidden: true})
	}
	return nil
})
```

Command results are `Respond`, `RunAgent`, or the zero value to pass; struct inputs that fail validation also pass. Event keys (`EventToolCall`, `EventToolResult`, `EventUserMessage`, `EventAgentFinished`, ...) decode typed payloads; `CustomEvent(name)` covers others. A zero `EventResult` means no change; `Block` stops the chain; `Input`/`Output` replace values for later handlers. `SystemPromptPatch` fields are pointers (`extension.Ptr`), so an empty `Replace` clears the prompt.

Call contexts carry `CWD`, `ConversationID`, `RunnerID`, and other metadata, plus `Log` (`*slog.Logger` writing JSON to stderr), `Storage`, `ResolveWorkspacePath`, `UI` (`Input`, `Confirm`, `Select`, `Notify`, `AppendTranscript`, `SetWidget`, `RemoveWidget`, `OpenSurface`), `AcquireBackgroundTask`, and on tools `Update`, `ForkConversation`, and `AcquireBrowser`. The handler `ctx` is cancelled with the request. Use the standard library for files and processes.

Test with the real dispatcher:

```go
h := extensiontest.New(ext, nil) // Options.Host answers host requests
defer h.Close()
result, err := h.ExecuteTool(ctx, "get_weather", map[string]any{"location": "London"})
```

## Runner RPC

In a standalone extension, register a method for a [web plugin](web-plugins.md#workspace-panels-and-runner-rpc) before `ext.Main()` or in `OnInitialize`:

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

Return a JSON value, not a tool result. The SDK validates inferred schemas or explicit `InputSchema` and `OutputSchema` overrides. The [dedicated runner host](extensions.md#workspace-rpc) supplies `CWD`, `RunnerID`, `ConversationID` (empty for drafts), `UserID`, `Roles`, `Plugin` and trusted `Config()`. Honor context cancellation. For a UI that only needs the CWD use the web plugin's `useWorkspace()` instead.

## Agent sessions

```go
client := agent.NewClient(agent.ClientOptions{Server: server, Runner: runner}) // empty values use CLI config
defer client.Close()
session, err := client.CreateSession(ctx, agent.SessionOptions{
	CWD:     "/runner/workspace",
	Profile: "coding",
	Options: agent.ExecutionOptions{NoTools: agent.Ptr(true), MaxTurns: agent.Ptr(3)},
})
response, err := session.RunAndWait(ctx, agent.RunOptions{Message: "Summarize README.md"})
for event, err := range session.Stream(ctx, agent.RunOptions{Message: "Go on"}) { /* typed event.Data */ }
unsubscribe := session.Subscribe(func(event agent.Event) { /* every run */ })
result, err := session.Steer(ctx, "Focus on tests") // only during a run
```

`ExecutionOptions` pointer and slice fields send explicit `false`, `0`, and empty lists; unset values keep daemon defaults. `Resume` continues a conversation; `ParentConversationID` creates a child and cannot be combined with `Resume`. Cancelling `ctx` cancels the turn and returns the context error. Event data types include `AssistantMessageDelta`, `ToolCall`, `ToolResult`, `ContextCompacted`, and `Response` (for `agent.end`).

Inline extensions run callbacks in your process:

```go
session, err := client.CreateSession(ctx, agent.SessionOptions{
	Extensions: []*extension.Extension{ext},
	UI: &agent.UIHandlers{Confirm: func(ctx context.Context, r extension.ConfirmRequest) (bool, error) { return true, nil }},
})
```

They are identified as `inline-1`, `inline-2`, and so on, stay subject to tool and extension policy, are never replayed after a disconnect, and must be passed again in the same order when resuming. Nil UI handlers report the interaction as unavailable. Inline extensions cannot acquire the runner-local browser.

Check or stop a conversation without a session, for example one a crashed process left running:

```go
status, err := client.GetConversationStatus(ctx, conversationID) // errors.Is(err, agent.ErrConversationNotFound)
if status.LatestTurn != nil && !status.LatestTurn.Terminal() {
	err = client.StopConversation(ctx, conversationID, agent.StopConversationOptions{TurnID: status.LatestTurn.ID})
}
```

Each call runs a short-lived `kodelet acp` that never selects a runner. `LatestTurn.Status` is `accepted`, `running`, `succeeded`, `failed`, `cancelled`, or `interrupted`; `Result` holds a succeeded turn's reply. `StopConversation` returns once the stop is accepted, and a `TurnID` also prevents an accepted turn from starting. Older Kodelet versions return `agent.ErrConversationsUnsupported`.

Search saved conversations and read a transcript the same way, without shelling out to `kodelet conversation`:

```go
results, err := client.SearchConversations(ctx, `"search index" sqlite`, agent.SearchConversationsOptions{CWD: "/srv/project", Limit: 5})
for _, found := range results.Conversations {
	fmt.Println(found.ID, found.Title, found.Matches)
}
conversation, err := client.GetConversation(ctx, conversationID, agent.GetConversationOptions{}) // errors.Is(err, agent.ErrConversationNotFound)
fmt.Println(conversation.Markdown)
```

Search follows `kodelet conversation search`, most relevant first: bare words match as prefixes, `"quoted text"` matches an exact phrase, and all terms must appear in the same message. `CWD` and `RunnerID` filter results; `Limit` (1-100, default 10) and `Offset` page through them; and `Matches` (1-10, default 3) sets the highlighted excerpts per conversation, with matched terms wrapped in `**`. `Total` counts every match, and a nonzero `SearchPending` means the index is still catching up. `GetConversation` returns `Markdown` by default, the transcript with tool calls and results after a metadata header, as `kodelet conversation show --format markdown` prints it; `Format: agent.ConversationMessages` returns role and content `Messages` instead, and `TruncateToolResults` shortens verbose tool results in Markdown.

Run read-only SQL over the daemon's conversation event log, the tables listed by `kodelet conversation query --help`:

```go
result, err := client.QueryConversations(ctx, "SELECT conversation_id, entry_index, content FROM events WHERE kind = 'tool-result' AND is_error", agent.QueryConversationsOptions{MaxRows: 10})
var rpcErr *agent.RPCError // a rejected query, such as a syntax error, explains why in rpcErr.Message
```

`MaxRows` is 1-1000 (0 uses 100) and `MaxCellChars` 1-100000 (0 uses 4000); values decode as `float64`, `string`, or `nil`, integers beyond ±(2^53-1) arrive as decimal strings, and cut text ends with `… [+N chars]`. `Truncated`, `TruncatedCells`, and `IndexPending` report rows left out, values cut, and conversations not yet indexed. Older daemons return `agent.ErrConversationQueryUnsupported`.

## Task progress

```go
progress := taskprogress.New(tc, taskprogress.Options{Kind: "code_search", Task: task, CWD: tc.CWD, RunningTitle: "Searching code", CompletedTitle: "Searched code", FailedTitle: "Code search failed", RespondingDetail: "writing summary"})
_ = progress.Start(ctx)
progress.Attach(session)
_, err := session.RunAndWait(ctx, agent.RunOptions{Message: task})
snapshot := progress.Finish(ctx, err == nil, "")
```

Mustache `renderTemplate` is not included in the Go SDK. MCP support is provided separately by the native `kodelet-extension-mcp` executable, bundled with Kodelet's RPM/DEB packages and standalone installer.
