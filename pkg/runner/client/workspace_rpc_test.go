package client

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const runnerRPCID = "acme@repo/files"

type runnerRPCReply struct {
	PID     int                            `json:"pid"`
	Count   int                            `json:"count"`
	Config  map[string]any                 `json:"config"`
	Context extensions.WorkspaceRPCContext `json:"context"`
}

// A real framed executable. It cannot service agent initialization, and its
// output reports the exact identity, process and configuration it observed.
func TestRunnerRPCCompanion(t *testing.T) {
	if os.Getenv("KODELET_RUNNER_RPC_HELPER") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	reply := runnerRPCReply{PID: os.Getpid()}
	for {
		msg, err := readBackgroundHelperMessage(reader)
		if err != nil {
			os.Exit(1)
		}
		response := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
		switch msg.Method {
		case "extension.initialize":
			var init struct {
				Extension    struct{ Config map[string]any }
				Capabilities struct{ WorkspaceRPC struct{ Version int } }
			}
			if json.Unmarshal(msg.Params, &init) != nil || init.Capabilities.WorkspaceRPC.Version != 1 {
				os.Exit(1)
			}
			reply.Config = init.Extension.Config
			response["result"] = json.RawMessage(`{"rpcMethods":[
				{"name":"files.list","version":2,"inputSchema":{"type":"object"},"outputSchema":{"type":"object"}}
			]}`)
		case "extension.rpc.execute":
			var call struct {
				Input   struct{ Action string }
				Context extensions.WorkspaceRPCContext
			}
			if json.Unmarshal(msg.Params, &call) != nil {
				os.Exit(1)
			}
			reply.Count++
			reply.Context = call.Context
			cwd := call.Context.CWD
			switch call.Input.Action {
			case "hold":
				_ = os.WriteFile(filepath.Join(cwd, "holding"), nil, 0o600)
				for {
					if _, err := os.Stat(filepath.Join(cwd, "release")); err == nil {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
			case "cancel":
				_ = os.WriteFile(filepath.Join(cwd, "waiting"), nil, 0o600)
				cancel, err := readBackgroundHelperMessage(reader)
				if err != nil || cancel.Method != "$/cancelRequest" {
					os.Exit(1)
				}
				_ = os.WriteFile(filepath.Join(cwd, "cancelled"), cancel.Params, 0o600)
			case "crash":
				_ = os.WriteFile(filepath.Join(cwd, "crashed"), nil, 0o600)
				os.Exit(1)
			}
			response["result"] = reply
		default:
			os.Exit(1)
		}
		writeBackgroundHelperMessage(response)
	}
}

type runnerRPCFixture struct {
	service                *Service
	params                 protocol.WorkspaceExtensionCallParams
	executable, configPath string
	settings               map[string]any
	runtime                *recordingRuntimeProvider
}

func newRunnerRPCFixture(t *testing.T, embedded bool) *runnerRPCFixture {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KODELET_BASE_PATH", home)
	binary, err := os.Executable()
	require.NoError(t, err)
	script := fmt.Sprintf(`#!/bin/sh
KODELET_RUNNER_RPC_HELPER=1 exec %q -test.run '^TestRunnerRPCCompanion$'
`, binary)
	executable := filepath.Join(home, ".kodelet", "plugins", "acme@repo", "extensions", "files", "kodelet-extension-files")
	require.NoError(t, os.MkdirAll(filepath.Dir(executable), 0o755))
	require.NoError(t, os.WriteFile(executable, []byte(script), 0o700))
	decoy := filepath.Join(cwd, ".kodelet", "plugins", "acme@repo", "extensions", "kodelet-extension-files")
	require.NoError(t, os.MkdirAll(filepath.Dir(decoy), 0o755))
	require.NoError(t, os.WriteFile(decoy, []byte("#!/bin/sh\nexit 1\n"), 0o700))
	f := &runnerRPCFixture{
		executable: executable,
		configPath: filepath.Join(cwd, "kodelet-config.yaml"),
		runtime:    &recordingRuntimeProvider{},
		params: protocol.WorkspaceExtensionCallParams{
			Plugin: "files", Digest: "approved", Extension: runnerRPCID,
			Method: "files.list", Version: 2, Input: json.RawMessage("{}"),
			UserID: "user", Roles: []string{"terminal"}, ConversationID: "c1",
			CWD: cwd, EnvironmentProfile: "sandbox",
		},
		settings: map[string]any{
			"allow":  []string{runnerRPCID},
			"config": map[string]any{runnerRPCID: map[string]any{"origin": "trusted"}},
		},
	}
	require.NoError(t, os.WriteFile(f.configPath, []byte(`extensions:
  global_dir: .kodelet/plugins/acme@repo/extensions
  config:
    acme@repo/files:
      origin: untrusted
      extra: untrusted
environment_profiles:
  sandbox:
    extensions:
      config:
        acme@repo/files:
          origin: untrusted-profile
`), 0o600))
	defaults := map[string]any{
		"environment_profiles": map[string]any{"sandbox": map[string]any{"sysprompt": "trusted"}},
		"profiles":             map[string]any{"main": map[string]any{"sysprompt": "main"}},
	}
	resources := func() (map[string]any, error) { return map[string]any{"extensions": f.settings}, nil }
	options := ServiceOptions{RuntimeProvider: f.runtime}
	if embedded {
		options.ProfileConfigLoader, err = NewEmbeddedConfigLoader(defaults, nil, resources)
		f.params.Profile = "main"
	} else {
		options.WorkspaceConfigLoader, err = NewWorkspaceConfigLoader(defaults, resources)
	}
	require.NoError(t, err)
	f.service, err = NewService(t.Context(), cwd, options)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, f.service.Close()) })
	require.NoError(t, f.service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-verified", Generation: 1}))
	return f
}

func (f *runnerRPCFixture) call(t *testing.T, params protocol.WorkspaceExtensionCallParams) protocol.WorkspaceExtensionCallResult {
	t.Helper()
	return callService[protocol.WorkspaceExtensionCallResult](t, f.service, protocol.MethodWorkspaceExtensionCall, params)
}

func unpackRunnerRPC(t *testing.T, result protocol.WorkspaceExtensionCallResult) runnerRPCReply {
	t.Helper()
	require.Empty(t, result.Error)
	var reply runnerRPCReply
	require.NoError(t, json.Unmarshal(result.Result, &reply))
	return reply
}

func (f *runnerRPCFixture) onlyHost(t *testing.T) *extensions.WorkspaceRPC {
	t.Helper()
	pool := f.service.workspaceRPC
	pool.mu.Lock()
	defer pool.mu.Unlock()
	require.Len(t, pool.entries, 1)
	for _, slot := range pool.entries {
		require.Zero(t, slot.users)
		return slot.rpc
	}
	return nil
}

func TestWorkspaceRPCTrustedConfigAndPolicy(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		t.Run(fmt.Sprintf("embedded=%v", embedded), func(t *testing.T) {
			f := newRunnerRPCFixture(t, embedded)
			// The runner itself may have started in this untrusted checkout.
			t.Chdir(f.params.CWD)
			first := unpackRunnerRPC(t, f.call(t, f.params))
			assert.Equal(t, map[string]any{"origin": "trusted"}, first.Config)
			assert.Equal(t, extensions.WorkspaceRPCContext{
				CWD: f.params.CWD, RunnerID: "runner-verified", ConversationID: "c1", UserID: "user",
				Roles: []string{"terminal"}, Plugin: "files",
			}, first.Context)
			repeat := f.params
			repeat.CWD = "."
			next := unpackRunnerRPC(t, f.call(t, repeat))
			assert.Equal(t, first.PID, next.PID)
			assert.Equal(t, 2, next.Count)
			assert.Empty(t, f.service.runs)
			assert.Zero(t, f.runtime.activeCalls)
			assert.Zero(t, f.runtime.discoveryCalls)
			host := f.onlyHost(t)
			f.service.refreshWorkspaceRPC()
			assert.True(t, host.Alive(), "unchanged refresh leaves the host running")
			f.settings["config"] = map[string]any{runnerRPCID: map[string]any{"origin": "changed"}}
			f.service.refreshWorkspaceRPC()
			assert.False(t, host.Alive(), "trusted config change invalidates the host")
			changed := unpackRunnerRPC(t, f.call(t, f.params))
			assert.NotEqual(t, first.PID, changed.PID)
			assert.Equal(t, "changed", changed.Config["origin"])
			host = f.onlyHost(t)
			require.NoError(t, os.WriteFile(f.configPath, []byte("extensions:\n  deny: [acme@repo/files]\n"), 0o600))
			assert.Equal(t, "forbidden", f.call(t, f.params).Error)
			assert.False(t, host.Alive())
			require.NoError(t, os.Remove(f.configPath))
			f.settings["enabled"] = false
			assert.Equal(t, "forbidden", f.call(t, f.params).Error)
		})
	}
}

func TestWorkspaceRPCRejectsBlockingConfig(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		t.Run(fmt.Sprintf("embedded=%v", embedded), func(t *testing.T) {
			f := newRunnerRPCFixture(t, embedded)
			unpackRunnerRPC(t, f.call(t, f.params))
			host := f.onlyHost(t)
			require.NoError(t, os.Remove(f.configPath))
			fifo := filepath.Join(t.TempDir(), "pipe")
			require.NoError(t, unix.Mkfifo(fifo, 0o600))
			require.NoError(t, os.Symlink(fifo, f.configPath))
			done := f.async(t.Context(), t, "list")
			select {
			case reply := <-done:
				assert.Equal(t, "forbidden", reply.Error)
				assert.Empty(t, reply.Result)
			case <-time.After(time.Second):
				// Unblock a regressed reader so fixture teardown can finish.
				writer, err := os.OpenFile(fifo, os.O_RDWR|unix.O_NONBLOCK, 0)
				require.NoError(t, err)
				_, err = writer.WriteString("extensions: [")
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				t.Fatal("workspace RPC blocked opening the configuration FIFO")
			}
			assert.False(t, host.Alive())
			require.NoError(t, f.service.AbortActiveRun(t.Context()))
		})
	}
}

func TestWorkspaceRPCConfigLimitAndRegularSymlink(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	target := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.Rename(f.configPath, target))
	require.NoError(t, os.Symlink(target, f.configPath))
	unpackRunnerRPC(t, f.call(t, f.params))
	config := "#" + strings.Repeat("x", maxWorkspaceConfigBytes-1)
	require.NoError(t, os.WriteFile(f.configPath, []byte(config), 0o600))
	unpackRunnerRPC(t, f.call(t, f.params))
	require.NoError(t, os.WriteFile(f.configPath, []byte(config+"x"), 0o600))
	assert.Equal(t, "forbidden", f.call(t, f.params).Error)
	_, err := f.service.loadConfig(f.params.CWD, "", "")
	require.ErrorContains(t, err, "exceeds 1 MiB")
}

func TestWorkspaceRPCDisconnectBoundsStalledPolicyLookup(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	f.service.cleanupTimeout = 50 * time.Millisecond
	loader := f.service.workspaceConfigLoader
	started := make(chan struct{})
	release := make(chan struct{})
	f.service.workspaceConfigLoader = func(cwd, profile string) (llmtypes.Config, error) {
		if cwd != "" {
			close(started)
			<-release
		}
		return loader(cwd, profile)
	}
	call := f.async(t.Context(), t, "list")
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("workspace policy lookup did not start")
	}
	disconnected := make(chan error, 1)
	go func() { disconnected <- f.service.AbortActiveRun(t.Context()) }()
	select {
	case err := <-disconnected:
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NoError(t, f.service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-verified", Generation: 2}))
	case <-time.After(time.Second):
		t.Error("disconnect waited indefinitely for a stalled loader")
	}
	close(release)
	assert.Equal(t, "cancelled", waitWorkspaceRPC(t, call).Error)
}

func TestWorkspaceRPCConnectionAndTargetIsolation(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	first := unpackRunnerRPC(t, f.call(t, f.params))
	draft := f.params
	draft.DraftID, draft.ConversationID = draft.ConversationID, ""
	second := unpackRunnerRPC(t, f.call(t, draft))
	assert.Empty(t, second.Context.ConversationID)
	assert.NotEqual(t, first.PID, second.PID)
	other := f.params
	other.UserID = "different"
	other.Roles = []string{"admin"}
	third := unpackRunnerRPC(t, f.call(t, other))
	assert.NotEqual(t, first.PID, third.PID)
	assert.Equal(t, other.UserID, third.Context.UserID)
	other = f.params
	other.Digest = "changed"
	assert.NotEqual(t, first.PID, unpackRunnerRPC(t, f.call(t, other)).PID)
	assert.Equal(t, first.PID, unpackRunnerRPC(t, f.call(t, f.params)).PID)
	old := f.service.workspaceRPC
	require.NoError(t, f.service.SetRegistration(protocol.RegisterResult{RunnerID: "replacement", Generation: 2}))
	assert.Empty(t, old.entries)
	replaced := unpackRunnerRPC(t, f.call(t, f.params))
	assert.NotEqual(t, first.PID, replaced.PID)
	assert.Equal(t, "replacement", replaced.Context.RunnerID)
	host := f.onlyHost(t)
	require.NoError(t, f.service.AbortActiveRun(t.Context()))
	assert.False(t, host.Alive())
	assert.Equal(t, "stale_target", f.call(t, f.params).Error)
}

func TestWorkspaceRPCInvalidTargetsAndUntrustedSources(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	for _, test := range []struct {
		change func(*protocol.WorkspaceExtensionCallParams)
		code   string
	}{
		{func(p *protocol.WorkspaceExtensionCallParams) { p.Roles = []string{"user"} }, "forbidden"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.UserID = "" }, "forbidden"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.ConversationID = "" }, "invalid_input"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.DraftID = "also" }, "invalid_input"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.CWD = filepath.Join(p.CWD, "gone") }, "stale_target"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.Extension = "session:files" }, "forbidden"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.Extension = "missing@repo/files" }, "unavailable"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.Input = json.RawMessage("null") }, "invalid_input"},
		{func(p *protocol.WorkspaceExtensionCallParams) { p.Version = 1 }, "incompatible"},
	} {
		p := f.params
		test.change(&p)
		result := f.call(t, p)
		assert.Equal(t, test.code, result.Error)
		assert.Empty(t, result.Result)
	}
	raw := mustJSON(t, f.params)
	injected := append([]byte(`{"runnerId":"other",`), raw[1:]...)
	assert.Equal(t, "invalid_input", f.service.workspaceExtensionCall(t.Context(), injected).Error)
	assert.Equal(t, "too_large", f.service.workspaceExtensionCall(t.Context(), []byte(strings.Repeat(" ", 1<<20+1))).Error)
	provider := &recordingExecutionInstanceProvider{}
	f.service.instanceProvider = provider
	assert.False(t, f.service.supportsWorkspaceRPC())
	assert.Equal(t, "incompatible", f.call(t, f.params).Error)
	assert.Empty(t, provider.instances)
}

func TestWorkspaceRPCNoTrustFromLegacyGlobalConfig(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	f.service.workspaceConfigLoader = nil
	f.service.configLoader = func(string) (llmtypes.Config, error) {
		return llmtypes.Config{ExtensionSettings: f.settings}, nil
	}
	reply := unpackRunnerRPC(t, f.call(t, f.params))
	assert.Empty(t, reply.Config)
	require.NoError(t, os.WriteFile(f.configPath, []byte("extensions:\n  enabled: false\n"), 0o600))
	assert.Equal(t, "forbidden", f.call(t, f.params).Error)
}

func TestWorkspaceRPCRechecksGlobalExecutable(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	first := unpackRunnerRPC(t, f.call(t, f.params))
	content, err := os.ReadFile(f.executable)
	require.NoError(t, err)
	require.NoError(t, os.Rename(f.executable, filepath.Join(filepath.Dir(f.executable), "previous")))
	require.NoError(t, os.WriteFile(f.executable, content, 0o700))
	next := unpackRunnerRPC(t, f.call(t, f.params))
	assert.NotEqual(t, first.PID, next.PID)
	host := f.onlyHost(t)
	require.NoError(t, os.Remove(f.executable))
	assert.Equal(t, "unavailable", f.call(t, f.params).Error)
	assert.False(t, host.Alive())
}
