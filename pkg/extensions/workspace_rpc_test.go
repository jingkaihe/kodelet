package extensions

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testWorkspaceMethod = `{
	"name":"files.read","version":3,
	"inputSchema":{"type":"string"},
	"outputSchema":{"type":["object","integer","null"]}
}`

func TestWorkspaceRPCHelper(t *testing.T) {
	if os.Getenv("KODELET_TEST_RPC_HELPER") != "1" {
		return
	}
	cwd := os.Getenv(workspaceCWDEnvKey)
	reader := bufio.NewReader(os.Stdin)
	for {
		req, err := readIncomingMessage(reader)
		if err != nil {
			os.Exit(1)
		}
		var id int64
		_ = json.Unmarshal(req.ID, &id)
		_ = os.WriteFile(filepath.Join(cwd, req.Method), req.Params, 0o600)
		switch req.Method {
		case "extension.initialize":
			writeHelperResponse(id, json.RawMessage(os.Getenv("KODELET_TEST_RPC_REGISTRATION")), nil)
		case "extension.rpc.execute":
			var params struct{ Input string }
			_ = json.Unmarshal(req.Params, &params)
			switch params.Input {
			case "invalid":
				writeHelperResponse(id, nil, &rpcError{Code: -32602, Message: "secret"})
			case "failed":
				writeHelperResponse(id, nil, &rpcError{Code: -32603, Message: "secret"})
			case "bad-output":
				writeHelperResponse(id, "secret", nil)
			case "null":
				writeHelperResponse(id, json.RawMessage("null"), nil)
			case "large-number":
				writeHelperResponse(id, json.RawMessage("9007199254740993"), nil)
			case "oversize":
				fmt.Fprint(os.Stdout, "Content-Length: 1073741824\r\n\r\n")
			case "reverse":
				_ = writeFrame(os.Stdout, []byte(`{"jsonrpc":"2.0","id":10,"method":"kodelet.ui.notify"}`))
			case "wait":
				cancel, err := readIncomingMessage(reader)
				if err != nil || cancel.Method != "$/cancelRequest" {
					os.Exit(1)
				}
				_ = os.WriteFile(filepath.Join(cwd, "cancel"), cancel.Params, 0o600)
				time.Sleep(time.Minute)
			default:
				writeHelperResponse(id, req.Params, nil)
			}
		default:
			os.Exit(1)
		}
	}
}

func workspaceRPCFixture(t *testing.T, registration string) (*WorkspaceExtension, WorkspaceRPCContext) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KODELET_BASE_PATH", home)
	t.Setenv("KODELET_TEST_RPC_REGISTRATION", registration)
	binary, err := os.Executable()
	require.NoError(t, err)
	writeExecutable(t, filepath.Join(home, ".kodelet", "plugins", "a@b", "extensions", "kodelet-extension-files"),
		fmt.Sprintf(`#!/bin/sh
KODELET_TEST_RPC_HELPER=1 exec %q -test.run '^TestWorkspaceRPCHelper$'
`, binary))
	config := DefaultConfig()
	config.Config = map[string]map[string]any{"a@b/files": {"scope": "trusted"}}
	snapshot, err := ResolveWorkspaceExtension("a@b/files", cwd, config, DefaultConfig())
	require.NoError(t, err)
	return snapshot, WorkspaceRPCContext{
		RunnerID: "r1", Plugin: "files", UserID: "u1", Roles: []string{"terminal"},
	}
}

func startWorkspaceRPC(t *testing.T) *WorkspaceRPC {
	t.Helper()
	snapshot, caller := workspaceRPCFixture(t, `{"host":"runner","tools":[{"name":"ignored"}],"rpcMethods":[`+testWorkspaceMethod+`]}`)
	rpc, err := snapshot.Start(t.Context(), caller)
	require.NoError(t, err)
	t.Cleanup(rpc.Close)
	return rpc
}

func TestWorkspaceRPCValidatesLiveContract(t *testing.T) {
	rpc := startWorkspaceRPC(t)
	ctx := t.Context()
	cwd := rpc.caller.CWD
	raw, err := os.ReadFile(filepath.Join(cwd, "extension.initialize"))
	require.NoError(t, err)
	var init initializeParams
	require.NoError(t, json.Unmarshal(raw, &init))
	assert.Equal(t, protocolVersion, init.ProtocolVersion)
	assert.Equal(t, map[string]any{"workspaceRpc": map[string]any{"version": 1.0}}, init.Capabilities)
	assert.Equal(t, map[string]any{"scope": "trusted"}, init.Extension.Config)
	assert.Equal(t, "a@b/files", init.Extension.ID)
	assert.Equal(t, "r1", init.Extension.RunnerID)
	assert.Equal(t, cwd, init.Extension.CWD)
	assert.Nil(t, rpc.process.client.host)

	_, err = rpc.Call(ctx, "ignored", 3, json.RawMessage(`"ok"`))
	require.ErrorIs(t, err, RPCIncompatible)
	_, err = rpc.Call(ctx, "files.read", 1, json.RawMessage(`"ok"`))
	require.ErrorIs(t, err, RPCIncompatible)
	_, err = rpc.Call(ctx, "files.read", 3, json.RawMessage(`{"path":"wrong type"}`))
	require.ErrorIs(t, err, RPCInvalidInput)
	assert.NoFileExists(t, filepath.Join(cwd, "extension.rpc.execute"))

	raw, err = rpc.Call(ctx, "files.read", 3, json.RawMessage(`"ok"`))
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{
		"name":"files.read","version":3,"input":"ok",
		"context":{"runnerId":"r1","userId":"u1","roles":["terminal"],"plugin":"files","cwd":%q}
	}`, cwd), string(raw))
	for input, expected := range map[string]string{"null": "null", "large-number": "9007199254740993"} {
		raw, err = rpc.Call(ctx, "files.read", 3, json.RawMessage(`"`+input+`"`))
		require.NoError(t, err)
		assert.Equal(t, expected, string(raw))
	}
}

func TestWorkspaceRPCRejectsInvalidRegistration(t *testing.T) {
	for reason, registration := range map[string]string{
		"daemon":         `{"host":"daemon","rpcMethods":[` + testWorkspaceMethod + `]}`,
		"tool only":      `{"tools":[{"name":"files.read"}]}`,
		"duplicate":      `{"rpcMethods":[` + testWorkspaceMethod + `,` + testWorkspaceMethod + `]}`,
		"bad name":       `{"rpcMethods":[` + strings.Replace(testWorkspaceMethod, "files.read", "rpc.read", 1) + `]}`,
		"version":        `{"rpcMethods":[` + strings.Replace(testWorkspaceMethod, ":3", ":0", 1) + `]}`,
		"external ref":   `{"rpcMethods":[` + strings.Replace(testWorkspaceMethod, `"type":"string"`, `"$ref":"file:///missing"`, 1) + `]}`,
		"bad schema":     `{"rpcMethods":[` + strings.Replace(testWorkspaceMethod, "integer", "invalid", 1) + `]}`,
		"missing schema": `{"rpcMethods":[` + strings.Replace(testWorkspaceMethod, "outputSchema", "nothing", 1) + `]}`,
	} {
		t.Run(reason, func(t *testing.T) {
			snapshot, caller := workspaceRPCFixture(t, registration)
			rpc, err := snapshot.Start(t.Context(), caller)
			require.ErrorIs(t, err, RPCIncompatible)
			assert.Nil(t, rpc)
		})
	}
}

func TestWorkspaceRPCBoundsAndSanitizes(t *testing.T) {
	for input, code := range map[string]WorkspaceRPCError{
		"invalid": RPCInvalidInput, "failed": RPCFailed, "bad-output": RPCFailed,
		"oversize": RPCTooLarge, "reverse": RPCFailed,
	} {
		t.Run(input, func(t *testing.T) {
			rpc := startWorkspaceRPC(t)
			out, err := rpc.Call(t.Context(), "files.read", 3, json.RawMessage(`"`+input+`"`))
			require.Equal(t, code, err)
			assert.Empty(t, out)
		})
	}
	rpc := startWorkspaceRPC(t)
	input := json.RawMessage(`"` + strings.Repeat("a", workspaceRPCMaxBytes-2) + `"`)
	_, err := rpc.Call(t.Context(), "files.read", 3, input)
	require.ErrorIs(t, err, RPCTooLarge)
	assert.NoFileExists(t, filepath.Join(rpc.caller.CWD, "extension.rpc.execute"))
	_, err = readWorkspaceResponse(bufio.NewReader(strings.NewReader(strings.Repeat("a", 8192))))
	require.ErrorIs(t, err, RPCTooLarge)
}

func TestWorkspaceRPCCancelsAndReapsUnresponsiveProcess(t *testing.T) {
	rpc := startWorkspaceRPC(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := rpc.Call(ctx, "files.read", 3, json.RawMessage(`"wait"`))
		done <- err
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(rpc.caller.CWD, "extension.rpc.execute"))
		return err == nil
	}, 5*time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("unresponsive handler outlived cancellation grace")
	}
	raw, err := os.ReadFile(filepath.Join(rpc.caller.CWD, "cancel"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":2}`, string(raw))
	assert.False(t, rpc.Alive())
}
