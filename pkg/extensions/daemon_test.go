package extensions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDaemonExtensionProcess is an extension whose registrations come from its
// config. Its tool "query" asks the host, "context" echoes its call context,
// and "exit" crashes.
func TestDaemonExtensionProcess(_ *testing.T) {
	if os.Getenv("KODELET_TEST_DAEMON_EXTENSION") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	var pending int64
	for {
		payload, err := readFrame(reader)
		if err != nil {
			os.Exit(0)
		}
		var message struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		_ = json.Unmarshal(payload, &message)
		switch message.Method {
		case "extension.initialize":
			var params initializeParams
			_ = json.Unmarshal(message.Params, &params)
			_ = os.WriteFile(os.Args[len(os.Args)-1]+".params", message.Params, 0o600)
			result := InitializeResult{Name: params.Extension.ID, Version: "1.0.0"}
			if host, ok := params.Extension.Config["host"].(string); ok {
				result.Host = Host(host)
			}
			if params.Extension.Config["hook"] == true {
				result.Subscriptions = []Subscription{{Event: EventToolCall}}
				result.Commands = []CommandRegistration{{Name: "x", Description: "x"}}
			}
			prefix, _ := params.Extension.Config["prefix"].(string)
			for _, name := range []string{"query", "context", "fork", "exit"} {
				result.Tools = append(result.Tools, ToolRegistration{Name: prefix + name, Description: name, InputSchema: map[string]any{"type": "object"}})
			}
			writeHelperResponse(message.ID, result, nil)
		case "extension.tool.execute":
			var params executeToolParams
			_ = json.Unmarshal(message.Params, &params)
			switch params.Name {
			case "exit":
				os.Exit(1)
			case "query", "fork":
				pending = message.ID
				method := ConversationQueryMethod
				if params.Name == "fork" {
					method = ConversationForkMethod
				}
				request, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 900, "method": method, "parentId": message.ID, "params": params.Input})
				fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(request), request)
			default:
				content, _ := json.Marshal(params.Context)
				writeHelperResponse(message.ID, ToolExecutionResult{Content: string(content)}, nil)
			}
		case "":
			content := string(message.Result)
			if message.Error != nil {
				content = fmt.Sprintf("error %d: %s", message.Error.Code, message.Error.Message)
			}
			writeHelperResponse(pending, ToolExecutionResult{Content: content}, nil)
		}
	}
}

func installDaemonExtension(t *testing.T, dir, name string) string {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	path := filepath.Join(dir, "kodelet-extension-"+name)
	return writeExecutable(t, path, fmt.Sprintf("#!/bin/sh\nKODELET_TEST_DAEMON_EXTENSION=1 exec %q -test.run '^TestDaemonExtensionProcess$' -- %q\n", executable, path))
}

type fakeDaemonServices struct{ err error }

func (f fakeDaemonServices) QueryConversations(_ context.Context, request convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
	return convtypes.EventQueryResponse{Columns: []string{"sql"}, Rows: [][]any{{request.SQL}}}, f.err
}

func startDaemonRuntime(t *testing.T, services DaemonServices, settings map[string]map[string]any, names ...string) *Runtime {
	t.Helper()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	dir := t.TempDir()
	var chosen []Extension
	for _, name := range names {
		installDaemonExtension(t, dir, name)
		ext, err := ResolveDaemonExtension(name, []string{dir})
		require.NoError(t, err)
		chosen = append(chosen, ext)
	}
	config := DefaultConfig()
	config.Config = settings
	runtime, err := NewDaemonRuntime(t.Context(), config, services, chosen)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
	return runtime
}

func callDaemonTool(t *testing.T, runtime *Runtime, name, input string) string {
	t.Helper()
	ctx := ContextWithRunnerID(t.Context(), "runner-1")
	ctx = tools.ContextWithToolContext(ctx, tools.ToolContext{ConversationID: "conversation-1", WorkingDir: "/on/the/runner"})
	for _, tool := range runtime.Tools() {
		if tool.Name() == name {
			return tool.Execute(ctx, nil, input).GetResult()
		}
	}
	t.Fatalf("tool %s is not registered", name)
	return ""
}

func TestDaemonRuntimeHostsDaemonExtensions(t *testing.T) {
	runtime := startDaemonRuntime(t, fakeDaemonServices{}, map[string]map[string]any{"central": {"host": "daemon"}}, "central")
	statuses := runtime.ExtensionStatuses()
	require.Len(t, statuses, 1)
	require.NoError(t, statuses[0].Err)
	assert.Equal(t, HostDaemon, statuses[0].Host)

	assert.Contains(t, callDaemonTool(t, runtime, "query", `{"sql":"SELECT 1"}`), `"rows":[["SELECT 1"]]`)
	assert.JSONEq(t, `{"conversationId":"conversation-1","runnerId":"runner-1","cwd":"/on/the/runner","invokedBy":"main"}`, callDaemonTool(t, runtime, "context", `{}`))
	assert.Contains(t, callDaemonTool(t, runtime, "fork", `{}`), "not available to daemon extensions")

	raw, err := os.ReadFile(statuses[0].Extension.ExecPath + ".params")
	require.NoError(t, err)
	var params initializeParams
	require.NoError(t, json.Unmarshal(raw, &params))
	assert.Equal(t, HostDaemon, params.Extension.Host)
	assert.Equal(t, map[string]any{"query": true}, params.Capabilities["conversations"])
	assert.NotContains(t, params.Capabilities, "ui")
	_, rpcErr := runtime.processes[0].HandleRPCRequest(t.Context(), ConversationQueryMethod, json.RawMessage(`{"sql":"SELECT 1"}`))
	require.NotNil(t, rpcErr, "authority ends with the tool call")
}

func TestDaemonRuntimeExplainsQueryErrors(t *testing.T) {
	settings := map[string]map[string]any{"central": {"host": "daemon"}}
	invalid := startDaemonRuntime(t, fakeDaemonServices{err: errors.Wrap(ErrInvalidConversationQuery, "no such column: x")}, settings, "central")
	assert.Equal(t, "error -32602: no such column: x", callDaemonTool(t, invalid, "query", `{}`))
}

func TestDaemonRuntimeRefusesWhatItCannotHost(t *testing.T) {
	runtime := startDaemonRuntime(t, fakeDaemonServices{}, map[string]map[string]any{
		"good":     {"host": "daemon"},
		"hooks":    {"host": "daemon", "hook": true, "prefix": "h_"},
		"same":     {"host": "daemon"},
		"unknown":  {"host": "cloud", "prefix": "u_"},
		"unstated": {"prefix": "r_"},
		"stated":   {"host": "runner", "prefix": "s_"},
	}, "good", "hooks", "same", "unknown", "unstated", "stated")
	found := map[string]string{}
	for _, status := range runtime.ExtensionStatuses() {
		found[status.Extension.ID] = string(status.Host)
		if status.Err != nil {
			found[status.Extension.ID] = status.Err.Error()
		}
	}
	assert.Equal(t, "daemon", found["good"])
	assert.Equal(t, "daemon extensions can provide only tools; this one also registers commands, event handlers", found["hooks"])
	assert.Contains(t, found["same"], "already provided by daemon extension good")
	assert.Contains(t, found["unknown"], `unknown extension host "cloud"`)
	assert.Contains(t, found["unstated"], "runs on the runner, not the daemon")
	assert.Equal(t, "runner", found["stated"])
	assert.Len(t, runtime.Tools(), 4, "one bad extension does not stop the others")
	assert.Equal(t, 1, runtime.ExtensionCount())
}

func TestRunnerLeavesDaemonExtensionsAlone(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	root := t.TempDir()
	installDaemonExtension(t, root, "central")
	installDaemonExtension(t, root, "local")
	config := DefaultConfig()
	config.Config = map[string]map[string]any{"central": {"host": "daemon"}, "local": {"prefix": "local_"}}
	runtime, err := NewRuntime(t.Context(), WithRoots(Root{Dir: root}), WithWorkingDir(t.TempDir()), WithConfig(config))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
	require.NoError(t, runtime.InitializationError(), "this is not a failure, so a reload still succeeds")
	assert.Equal(t, 1, runtime.ExtensionCount(), "the runner stops the daemon's extension")
	statuses := runtime.ExtensionStatuses()
	require.Len(t, statuses, 2)
	assert.Equal(t, HostDaemon, statuses[0].Host)
	assert.Empty(t, statuses[0].Tools)
	assert.Equal(t, HostRunner, statuses[1].Host)
	raw, err := os.ReadFile(filepath.Join(root, "kodelet-extension-local.params"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"host":"runner"`, "existing extensions see no change")
}

func TestDaemonRuntimeRestartsAnExtensionThatExits(t *testing.T) {
	runtime := startDaemonRuntime(t, fakeDaemonServices{}, map[string]map[string]any{"central": {"host": "daemon"}}, "central")
	process := runtime.processes[0]
	first, _ := process.rpcSession()
	callDaemonTool(t, runtime, "exit", `{}`)
	require.Eventually(t, func() bool {
		client, _ := process.rpcSession()
		return client != nil && client != first
	}, 3*daemonSuperviseInterval, 20*time.Millisecond, "it restarts without a tool call")
	assert.Contains(t, callDaemonTool(t, runtime, "query", `{"sql":"again"}`), "again")

	process.mu.Lock()
	process.disabled = true
	process.mu.Unlock()
	assert.True(t, process.isDisabled())
	process.enable()
	assert.False(t, process.isDisabled())
}

func TestDaemonRuntimeFollowsExtensionSettings(t *testing.T) {
	dir := t.TempDir()
	path := installDaemonExtension(t, dir, "central")
	ext, err := ResolveDaemonExtension("central", []string{dir})
	require.NoError(t, err)
	for _, config := range []Config{{Enabled: false}, {Enabled: true, Deny: []string{path}}} {
		runtime, err := NewDaemonRuntime(t.Context(), config, nil, []Extension{ext})
		require.NoError(t, err)
		assert.Empty(t, runtime.ExtensionStatuses())
		require.NoError(t, runtime.Close())
	}
}

func TestResolveDaemonExtension(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	path := installDaemonExtension(t, dir, "memory")
	installDaemonExtension(t, other, "memory")
	for _, entry := range []string{"memory", "kodelet-extension-memory", " memory ", path} {
		ext, err := ResolveDaemonExtension(entry, []string{".", dir, other})
		require.NoError(t, err, entry)
		assert.Equal(t, "memory", ext.ID)
		assert.Equal(t, filepath.Base(path), filepath.Base(ext.ExecPath))
		assert.Equal(t, SourceKindDaemon, ext.Kind)
	}
	for entry, message := range map[string]string{
		"":                          "required",
		"./memory":                  "a name or an absolute path",
		"missing":                   "does not exist",
		"/bin/sh":                   "must start with",
		dir + "/kodelet-extension-": "must start with",
	} {
		_, err := ResolveDaemonExtension(entry, []string{dir})
		require.ErrorContains(t, err, message, entry)
	}
	assert.NotEmpty(t, DaemonExtensionDirs())
}
