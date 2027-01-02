package extension_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/jingkaihe/kodelet/sdk/go/internal/jsonrpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	rpcInitialize = `{"jsonrpc":"2.0","id":1,"method":"extension.initialize","params":{
		"extension":{"id":"files","config":{"limit":12}},
		"capabilities":{"workspaceRpc":{"version":1}}
	}}`
	rpcRequest = `{"jsonrpc":"2.0","id":2,"method":"extension.rpc.execute","params":{
		"name":"files.list","version":2,"input":{"path":"src"},
		"context":{"cwd":"/work","runnerId":"r1","userId":"u1","roles":["admin"],"plugin":"files","config":{"limit":99}}
	}}`
	toolRequest = `{"jsonrpc":"2.0","id":3,"method":"extension.tool.execute","params":{"name":"files.list"}}`
)

type rpcInput struct {
	Path string `json:"path"`
}

func TestWorkspaceRPCStdio(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	ext.RegisterProfile(extension.ProfileRegistration{Name: "example", Provider: "openai", Model: "example"})
	extension.On(ext, extension.EventSessionEnd, func(context.Context, extension.SessionEndEvent, *extension.EventContext) (extension.EventResult, error) {
		t.Error("workspace connections must not run session.end")
		return extension.EventResult{}, nil
	})
	contexts := make(chan *extension.RPCContext, 2)
	ext.OnInitialize(func(context.Context, extension.InitializeParams) error {
		extension.RegisterRPC(ext, extension.RPC[rpcInput, rpcInput]{
			Name:    "files.list",
			Version: 2,
			Execute: func(_ context.Context, in rpcInput, rc *extension.RPCContext) (rpcInput, error) {
				contexts <- rc
				return in, nil
			},
		})
		return nil
	})
	w := serveWire(t, ext)
	init := w.call(rpcInitialize)
	require.Nil(t, init.Error)
	var result extension.InitializeResult
	require.NoError(t, json.Unmarshal(init.Result, &result))
	assert.Equal(t, "files", result.Name)
	assert.Empty(t, result.Subscriptions)
	assert.Empty(t, result.Profiles)
	require.Len(t, result.RPCMethods, 1)
	m := result.RPCMethods[0]
	assert.Equal(t, "files.list", m.Name)
	assert.Equal(t, 2, m.Version)
	assert.Equal(t, "object", m.InputSchema["type"])
	assert.Equal(t, m.InputSchema, m.OutputSchema)
	assert.NotContains(t, string(init.Result), `"host"`)

	response := w.call(rpcRequest)
	require.Nil(t, response.Error)
	assert.JSONEq(t, `{"path":"src"}`, string(response.Result))
	rc := receive(t, contexts)
	assert.Equal(t, "/work", rc.CWD)
	assert.Equal(t, "r1", rc.RunnerID)
	assert.Empty(t, rc.ConversationID)
	assert.Equal(t, "u1", rc.UserID)
	assert.Equal(t, []string{"admin"}, rc.Roles)
	assert.Equal(t, "files", rc.Plugin)
	assert.Equal(t, float64(12), rc.Config()["limit"])

	saved := strings.Replace(rpcRequest, `"cwd"`, `"conversationId":"c1","cwd"`, 1)
	require.Nil(t, w.call(saved).Error)
	assert.Equal(t, "c1", receive(t, contexts).ConversationID)
	require.Equal(t, jsonrpc.CodeMethodNotFound, w.call(toolRequest).Error.Code)
	require.NoError(t, w.closeInput())
	require.NoError(t, receive(t, w.served))
}

func rpcProbe(t *testing.T) extension.RPC[rpcInput, bool] {
	return extension.RPC[rpcInput, bool]{
		Name:    "files.list",
		Version: 2,
		Execute: func(context.Context, rpcInput, *extension.RPCContext) (bool, error) {
			t.Error("unexpected workspace RPC execution")
			return false, nil
		},
	}
}

func TestWorkspaceRPCRequiresDedicatedRunner(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	extension.RegisterRPC(ext, rpcProbe(t))
	checkAgent := func(w *wire, first string) {
		t.Helper()
		// Reinitialization cannot repurpose a running agent process.
		for _, init := range []string{first, rpcInitialize} {
			response := w.call(init)
			require.Nil(t, response.Error)
			assert.NotContains(t, string(response.Result), "rpcMethods")
			assert.NotContains(t, string(response.Result), "files.list")
		}
		require.Equal(t, jsonrpc.CodeMethodNotFound, w.call(rpcRequest).Error.Code)
	}
	checkAgent(serveWire(t, ext), strings.Replace(rpcInitialize, "workspaceRpc", "other", 1))
	checkAgent(serveWire(t, ext), strings.Replace(rpcInitialize, `"version":1`, `"version":2`, 1))
	checkAgent(runtimeWire(t, ext, extension.RuntimeOptions{}, nil), rpcInitialize)

	// Either the host or the extension can declare daemon placement.
	checkDaemon := func(host extension.Host, init string) {
		t.Helper()
		daemon := extension.New(extension.Metadata{Host: host})
		extension.RegisterRPC(daemon, rpcProbe(t))
		w := serveWire(t, daemon)
		require.Equal(t, jsonrpc.CodeInternalError, w.call(init).Error.Code)
		require.Equal(t, jsonrpc.CodeInvalidParams, w.call(rpcRequest).Error.Code)
	}
	checkDaemon("", strings.Replace(rpcInitialize, `"id":"files"`, `"id":"files","host":"daemon"`, 1))
	checkDaemon(extension.HostDaemon, rpcInitialize)
}

func TestWorkspaceRPCCancelDuringInitialize(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	extension.RegisterRPC(ext, rpcProbe(t))
	cancelled := make(chan struct{})
	ext.OnInitialize(func(ctx context.Context, _ extension.InitializeParams) error {
		<-ctx.Done()
		close(cancelled)
		return nil // A late success must not publish the methods.
	})
	w := serveWire(t, ext)
	w.send(rpcInitialize)
	require.Equal(t, jsonrpc.CodeMethodNotFound, w.call(toolRequest).Error.Code)
	require.Equal(t, jsonrpc.CodeInvalidParams, w.call(rpcRequest).Error.Code)
	w.send(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":1}}`)
	receive(t, cancelled)
	requireRPCCancelled(t, "1", w.next())
	require.Equal(t, jsonrpc.CodeInvalidParams, w.call(rpcRequest).Error.Code)
	require.Equal(t, jsonrpc.CodeMethodNotFound, w.call(rpcInitialize).Error.Code)
}

func TestWorkspaceRPCValidationAndSafeErrors(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	var calls atomic.Int32
	extension.RegisterRPC(ext, extension.RPC[rpcInput, any]{
		Name:         "files.list",
		Version:      2,
		InputSchema:  map[string]any{"type": "object", "required": []string{"path"}},
		OutputSchema: map[string]any{"type": "boolean"},
		Execute: func(_ context.Context, in rpcInput, _ *extension.RPCContext) (any, error) {
			calls.Add(1)
			switch in.Path {
			case "error":
				return nil, &extension.RPCError{Code: -32602, Message: "secret"}
			case "panic":
				panic("secret")
			case "invalid":
				return "secret", nil
			case "marshal":
				return make(chan int), nil
			}
			return false, nil
		},
	})
	w := serveWire(t, ext)
	require.Nil(t, w.call(rpcInitialize).Error)
	for _, change := range []struct{ from, to string }{
		{"files.list", "other"},
		{`"version":2`, `"version":1`},
		{`"input":{"path":"src"},`, ""},
		{`{"path":"src"}`, `{}`},
		{`{"path":"src"}`, "null"},
		{`"src"`, "42"},
		{`"plugin":"files",`, ""},
	} {
		req := strings.Replace(rpcRequest, change.from, change.to, 1)
		require.Equal(t, &jsonrpc.Error{Code: -32602, Message: "Invalid workspace RPC input"}, w.call(req).Error, req)
	}
	assert.Zero(t, calls.Load())
	for _, path := range []string{"error", "panic", "invalid", "marshal"} {
		response := w.call(strings.Replace(rpcRequest, "src", path, 1))
		require.Equal(t, &jsonrpc.Error{Code: -32603, Message: "Workspace RPC failed"}, response.Error, path)
	}
	assert.Equal(t, "false", string(w.call(rpcRequest).Result))
}

func requireRPCCancelled(t *testing.T, id string, response jsonrpc.Message) {
	t.Helper()
	require.Equal(t, id, string(response.ID))
	require.Equal(t, &jsonrpc.Error{Code: jsonrpc.CodeServerError, Message: "extension request cancelled"}, response.Error)
}

func TestWorkspaceRPCCancel(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	started := make(chan struct{})
	cancelled := make(chan error, 1)
	finish := make(chan struct{})
	extension.RegisterRPC(ext, extension.RPC[*rpcInput, *rpcInput]{
		Name:    "files.list",
		Version: 2,
		Execute: func(ctx context.Context, in *rpcInput, _ *extension.RPCContext) (*rpcInput, error) {
			if in != nil {
				close(started)
				<-ctx.Done()
				cancelled <- ctx.Err()
				<-finish
			}
			return in, nil // A late success must not be returned.
		},
	})
	w := serveWire(t, ext)
	require.Nil(t, w.call(rpcInitialize).Error)
	w.send(rpcRequest)
	receive(t, started)
	w.send(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":2}}`)
	require.ErrorIs(t, receive(t, cancelled), context.Canceled)
	response := w.call(strings.NewReplacer(`"id":2`, `"id":3`, `{"path":"src"}`, "null").Replace(rpcRequest))
	assert.Equal(t, "3", string(response.ID), "the cancelled handler is still running")
	assert.Equal(t, "null", string(response.Result))
	close(finish)
	requireRPCCancelled(t, "2", w.next())
}

func TestWorkspaceRPCRegistration(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	method := rpcProbe(t)
	extension.RegisterRPC(ext, method)
	for _, name := range []string{"", "1bad", "rpc.list", "files.*", strings.Repeat("x", 129), "files.list"} {
		invalid := method
		invalid.Name = name
		invalid.Version = 1
		assert.Panics(t, func() { extension.RegisterRPC(ext, invalid) }, name)
	}
	method.Name = "files.read"
	method.Version = 0
	assert.Panics(t, func() { extension.RegisterRPC(ext, method) })
	method.Version = 1
	method.InputSchema = map[string]any{"type": 42}
	assert.Panics(t, func() { extension.RegisterRPC(ext, method) })
	method.InputSchema = nil
	method.OutputSchema = map[string]any{"$ref": "#/missing"}
	assert.Panics(t, func() { extension.RegisterRPC(ext, method) })
	method.OutputSchema = nil
	method.Execute = nil
	assert.Panics(t, func() { extension.RegisterRPC(ext, method) })
}
