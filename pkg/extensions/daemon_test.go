package extensions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/tools"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDaemonExtensionProcess is an extension whose registrations come from its
// config. Its tool "query" asks the host, "context" echoes its call context,
// and "exit" crashes. With a profile, it refuses some hosts, as the SDKs do.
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
			if params.Extension.Config["profile"] == true {
				supported, _ := params.Capabilities["profiles"].(map[string]any)
				if supported["remote"] != true {
					writeHelperResponse(message.ID, nil, &rpcError{Code: -32000, Message: "profiles are not supported"})
					continue
				}
				result.Profiles = []ProfileRegistration{{Name: params.Extension.ID}}
			}
			prefix, _ := params.Extension.Config["prefix"].(string)
			for _, name := range []string{"query", "context", "fork", "exit"} {
				result.Tools = append(result.Tools, ToolRegistration{Name: prefix + name, Description: name, InputSchema: map[string]any{"type": "object"}})
			}
			result.ToolCards = []ToolCardRegistration{{Tool: prefix + "context", HTML: "<b>card</b>"}}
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

func echoQuery(_ context.Context, request convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
	if request.SQL == "" {
		return convtypes.EventQueryResponse{}, errors.New("a statement is required")
	}
	return convtypes.EventQueryResponse{Columns: []string{"sql"}, Rows: [][]any{{request.SQL}}}, nil
}

// daemonFixture runs daemon extensions from a folder and settings that a test can change.
type daemonFixture struct {
	*DaemonExtensions
	config Config
}

func newDaemonFixture(t *testing.T, settings map[string]map[string]any, names ...string) *daemonFixture {
	t.Helper()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	f := &daemonFixture{config: DefaultConfig()}
	f.config.DiscoverPath, f.config.GlobalDir, f.config.Config = false, t.TempDir(), settings
	for _, name := range names {
		installDaemonExtension(t, f.config.GlobalDir, name)
	}
	var err error
	f.DaemonExtensions, err = NewDaemonExtensions(t.Context(), echoQuery, func() (Config, error) { return f.config, nil })
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, f.Close()) })
	require.Eventually(t, func() bool { return len(f.ExtensionStatuses()) == len(names) }, 10*time.Second, 5*time.Millisecond)
	return f
}

func (f *daemonFixture) toolNames() []string {
	names := []string{}
	for _, tool := range f.Tools() {
		names = append(names, tool.Name())
	}
	return names
}

func (f *daemonFixture) process(id string) *Process {
	runtime := f.runtime()
	runtime.mu.RLock()
	defer runtime.mu.RUnlock()
	return runtime.processes[slices.IndexFunc(runtime.processes, func(p *Process) bool { return p.Extension.ID == id })]
}

func callDaemonTool(t *testing.T, runtime *daemonFixture, name, input string) string {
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
	runtime := newDaemonFixture(t, map[string]map[string]any{"central": {"host": "daemon"}}, "central")
	statuses := runtime.ExtensionStatuses()
	require.Len(t, statuses, 1)
	require.NoError(t, statuses[0].Err)
	assert.Equal(t, HostDaemon, statuses[0].Host)

	assert.Contains(t, callDaemonTool(t, runtime, "query", `{"sql":"SELECT 1"}`), `"rows":[["SELECT 1"]]`)
	assert.Equal(t, "error -32000: a statement is required", callDaemonTool(t, runtime, "query", "{}"))
	assert.JSONEq(t, `{"conversationId":"conversation-1","runnerId":"runner-1","cwd":"/on/the/runner","invokedBy":"main"}`, callDaemonTool(t, runtime, "context", `{}`))
	assert.Contains(t, callDaemonTool(t, runtime, "fork", `{}`), "not available to daemon extensions")

	pinned := runtime.Tools()
	index := slices.IndexFunc(pinned, func(tool tooltypes.Tool) bool { return tool.Name() == "context" })
	for range 2 {
		metadata := pinned[index].Execute(t.Context(), nil, "{}").StructuredData().Metadata.(*tooltypes.ExtensionToolMetadata)
		assert.Equal(t, "<b>card</b>", metadata.CardHTML, "a card belongs to its tool, wherever that runs and after a reload")
		require.NoError(t, runtime.Reload(t.Context()))
	}

	raw, err := os.ReadFile(statuses[0].Extension.ExecPath + ".params")
	require.NoError(t, err)
	var params initializeParams
	require.NoError(t, json.Unmarshal(raw, &params))
	assert.Equal(t, HostDaemon, params.Extension.Host)
	assert.Equal(t, map[string]any{"query": true}, params.Capabilities["conversations"])
	assert.NotContains(t, params.Capabilities, "ui")
	_, rpcErr := runtime.process("central").HandleRPCRequest(t.Context(), ConversationQueryMethod, json.RawMessage(`{"sql":"SELECT 1"}`))
	require.NotNil(t, rpcErr, "authority ends with the tool call")
}

func TestDaemonRuntimeRefusesWhatItCannotHost(t *testing.T) {
	runtime := newDaemonFixture(t, map[string]map[string]any{
		"hooks":    {"host": "daemon", "hook": true, "prefix": "h_"},
		"first":    {"host": "daemon"},
		"second":   {"host": "daemon"},
		"unknown":  {"host": "cloud", "prefix": "u_"},
		"unstated": {"prefix": "r_"},
		"stated":   {"host": "runner", "prefix": "s_"},
		"profile":  {"host": "daemon", "profile": true, "prefix": "p_"},
		"rush":     {"profile": true},
	}, "first", "second", "hooks", "unknown", "unstated", "stated", "profile", "rush")
	found := map[string]string{}
	for _, status := range runtime.ExtensionStatuses() {
		found[status.Extension.ID] = string(status.Host)
		if status.Err != nil {
			found[status.Extension.ID] = status.Err.Error()
		}
	}
	assert.Contains(t, found["hooks"], "can register only tools")
	assert.Contains(t, found["first"]+found["second"], "duplicate extension tool registration", "the first to answer keeps the name")
	assert.Contains(t, found["unknown"], `unknown extension host "cloud"`)
	assert.Equal(t, "runner", found["unstated"])
	assert.Equal(t, "runner", found["stated"])
	assert.Contains(t, found["profile"], "can register only tools")
	assert.Equal(t, "runner", found["rush"], "an extension with a profile can say that it belongs to a runner")
	assert.Len(t, runtime.Tools(), 4, "one bad extension does not stop the others")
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
	runtime := newDaemonFixture(t, map[string]map[string]any{"central": {"host": "daemon"}}, "central")
	process := runtime.process("central")
	first, _ := process.rpcSession()
	process.mu.Lock()
	process.failures = maxProcessFailures - 1 // One more disables a runner's extension for good.
	process.mu.Unlock()
	go runtime.runtime().keepRunning(10 * time.Millisecond)
	callDaemonTool(t, runtime, "exit", `{}`)
	require.Eventually(t, func() bool {
		client, _ := process.rpcSession()
		return client != nil && client != first
	}, 5*time.Second, 10*time.Millisecond, "it restarts without a tool call")
	assert.Contains(t, callDaemonTool(t, runtime, "query", `{"sql":"again"}`), "again")
}

func TestDaemonRuntimeFindsInstalledExtensions(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	home, onPath, workspace := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", onPath)
	t.Chdir(workspace)
	settings := map[string]map[string]any{}
	install := func(dir, name, id string) string {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		settings[id] = map[string]any{"host": "daemon", "prefix": name + "_"}
		return installDaemonExtension(t, dir, name)
	}
	install(filepath.Join(home, ".kodelet", "extensions"), "global", "global")
	install(filepath.Join(home, ".kodelet", "plugins", "org@repo", "extensions"), "plugin", "org@repo/plugin")
	install(onPath, "path", "path")
	denied := install(onPath, "denied", "denied")
	install(filepath.Join(workspace, ".kodelet", "extensions"), "repository", "repository")
	install(filepath.Join(workspace, ".kodelet", "plugins", "org@local", "extensions"), "local", "org@local/local")
	config := DefaultConfig()
	config.Config, config.Deny = settings, []string{denied}
	runtime, err := NewDaemonExtensions(t.Context(), nil, func() (Config, error) { return config, nil })
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
	require.Eventually(t, func() bool { return len(runtime.ExtensionStatuses()) >= 3 }, 10*time.Second, 5*time.Millisecond)
	var found []string
	for _, status := range runtime.ExtensionStatuses() {
		require.NoError(t, status.Err)
		found = append(found, status.Extension.ID)
	}
	assert.ElementsMatch(t, []string{"global", "org@repo/plugin", "path"}, found, "a workspace cannot add an extension to every conversation")

	config.Enabled = false
	disabled, err := NewDaemonExtensions(t.Context(), nil, func() (Config, error) { return config, nil })
	require.NoError(t, err)
	assert.Empty(t, disabled.ExtensionStatuses())
	require.NoError(t, disabled.Close())
}

func TestDaemonRuntimeDoesNotWaitForSlowExtensions(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	config := DefaultConfig()
	config.DiscoverPath, config.GlobalDir = false, t.TempDir()
	config.Config = map[string]map[string]any{"quick": {"host": "daemon"}}
	installDaemonExtension(t, config.GlobalDir, "quick")
	for i := range maxConcurrentExtensionInitializations {
		writeExecutable(t, filepath.Join(config.GlobalDir, fmt.Sprintf("kodelet-extension-a-slow-%d", i)), "#!/bin/sh\nexec sleep 60\n")
	}
	runtime, err := NewDaemonExtensions(t.Context(), nil, func() (Config, error) { return config, nil })
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(runtime.Tools()) == 4 }, 10*time.Second, 5*time.Millisecond)
	stopping := time.Now()
	require.NoError(t, runtime.Close())
	assert.Less(t, time.Since(stopping), 10*time.Second, "closing does not wait for them either")
}

func TestDaemonReloadFollowsChanges(t *testing.T) {
	settings := func(prefix string) map[string]any { return map[string]any{"host": "daemon", "prefix": prefix} }
	f := newDaemonFixture(t, map[string]map[string]any{"same": settings("same_"), "gone": settings("gone_"), "changed": settings("old_")}, "same", "gone", "changed", "local")
	same := f.process("same")

	installDaemonExtension(t, f.config.GlobalDir, "added")
	writeExecutable(t, filepath.Join(f.config.GlobalDir, "kodelet-extension-crashes"), "#!/bin/sh\nexit 1\n")
	require.NoError(t, os.Remove(filepath.Join(f.config.GlobalDir, "kodelet-extension-gone")))
	f.config.Config = map[string]map[string]any{"same": settings("same_"), "changed": settings("new_"), "added": settings("added_")}
	require.NoError(t, f.Reload(t.Context()), "a runner reports what never said where it belongs")
	names := strings.Join(f.toolNames(), " ")
	for _, prefix := range []string{"same_", "new_", "added_"} {
		assert.Contains(t, names, prefix+"query")
	}
	assert.NotContains(t, names, "old_")
	assert.NotContains(t, names, "gone_")
	assert.NotSame(t, same, f.process("same"), "it may have changed in ways the server cannot see")
	require.Eventually(t, func() bool { return isShutDown(same) }, 5*time.Second, 5*time.Millisecond)

	f.config.Config = map[string]map[string]any{"same": {"host": "runner"}}
	require.NoError(t, f.Reload(t.Context()))
	assert.Empty(t, f.Tools())
}

func TestDaemonReloadChangesNothingIfOneFails(t *testing.T) {
	settings := func(prefix string) map[string]any { return map[string]any{"host": "daemon", "prefix": prefix} }
	f := newDaemonFixture(t, map[string]map[string]any{"central": settings(""), "other": settings("old_")}, "central", "other")
	before, tools := f.process("central"), f.toolNames()
	unchanged := func(err error, message string) {
		t.Helper()
		require.ErrorContains(t, err, message)
		assert.Same(t, before, f.process("central"))
		assert.Equal(t, tools, f.toolNames())
		assert.Contains(t, callDaemonTool(t, f, "query", `{"sql":"SELECT 1"}`), "SELECT 1")
	}
	good := f.config.Config
	f.config.Config = map[string]map[string]any{"central": {"host": "daemon", "hook": true}, "other": settings("new_")}
	unchanged(f.Reload(t.Context()), "server extension central: daemon extensions can register only tools")
	f.config.Config = good

	program := filepath.Join(f.config.GlobalDir, "kodelet-extension-central")
	writeExecutable(t, program, "#!/bin/sh\nexit 1\n") // It worked before, so this is not left to the runner.
	unchanged(f.Reload(t.Context()), "server extension central: ")

	writeExecutable(t, program, "#!/bin/sh\nexec sleep 60\n")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	unchanged(f.Reload(ctx), context.DeadlineExceeded.Error())
	installDaemonExtension(t, f.config.GlobalDir, "central")

	load := f.load
	f.load = func() (Config, error) { return Config{}, errors.New("invalid settings") }
	unchanged(f.Reload(t.Context()), "invalid settings")
	f.load = load
	require.NoError(t, f.Reload(t.Context()))
}

func TestDaemonReloadLetsCallsFinish(t *testing.T) {
	f := newDaemonFixture(t, map[string]map[string]any{"central": {"host": "daemon"}}, "central")
	started, finish := make(chan struct{}), make(chan struct{})
	f.query = nil // Only new copies read it.
	old := f.process("central")
	old.queryConversations = func(ctx context.Context, request convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
		if request.SQL == "slow" {
			close(started)
			<-finish
		}
		return echoQuery(ctx, request)
	}
	pinned := f.Tools() // As a conversation in the middle of a run has them.
	answer := make(chan string, 1)
	go func() { answer <- callDaemonTool(t, f, "query", `{"sql":"slow"}`) }()
	<-started
	f.config.Config = map[string]map[string]any{"central": {"host": "daemon"}}
	f.query = func(context.Context, convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
		return convtypes.EventQueryResponse{Columns: []string{"new"}}, nil
	}
	require.NoError(t, f.Reload(t.Context()))
	index := slices.IndexFunc(pinned, func(tool tooltypes.Tool) bool { return tool.Name() == "query" })
	assert.Contains(t, pinned[index].Execute(t.Context(), nil, `{"sql":"x"}`).GetResult(), "new", "a later call uses the new copy")
	assert.False(t, isShutDown(old), "the old copy waits for its call")
	close(finish)
	assert.Contains(t, <-answer, "slow")
	require.Eventually(t, func() bool { return isShutDown(old) }, 5*time.Second, 5*time.Millisecond)

	f.config.Enabled = false
	require.NoError(t, f.Reload(t.Context()))
	removed := pinned[index].Execute(t.Context(), nil, "{}")
	assert.Contains(t, removed.GetError(), "no longer available")
}

func isShutDown(process *Process) bool {
	process.mu.Lock()
	defer process.mu.Unlock()
	return process.shutdown
}
