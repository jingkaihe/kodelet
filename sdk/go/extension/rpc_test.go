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
)

type rpcInput struct {
	Path string `json:"path"`
}

func TestWorkspaceRPCStdio(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	ext.RegisterProfile(extension.ProfileRegistration{Name: "example", Provider: "openai", Model: "example"})
	var ended atomic.Bool
	extension.On(ext, extension.EventSessionEnd, func(context.Context, extension.SessionEndEvent, *extension.EventContext) (extension.EventResult, error) {
		ended.Store(true)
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
	w.send(rpcInitialize)
	init := w.next()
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

	w.send(rpcRequest)
	response := w.next()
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

	w.send(strings.Replace(rpcRequest, `"cwd"`, `"conversationId":"c1","cwd"`, 1))
	require.Nil(t, w.next().Error)
	assert.Equal(t, "c1", receive(t, contexts).ConversationID)
	w.send(`{"jsonrpc":"2.0","id":3,"method":"extension.tool.execute","params":{"name":"files.list"}}`)
	require.Equal(t, jsonrpc.CodeMethodNotFound, w.next().Error.Code)
	require.NoError(t, w.closeInput())
	require.NoError(t, receive(t, w.served))
	assert.False(t, ended.Load())
}

func TestWorkspaceRPCRequiresDedicatedRunner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		init   string
		inline bool
		host   extension.Host
		reject bool
	}{
		{name: "ordinary", init: strings.Replace(rpcInitialize, "workspaceRpc", "other", 1)},
		{name: "transport version", init: strings.Replace(rpcInitialize, `"version":1`, `"version":2`, 1)},
		{name: "inline", init: rpcInitialize, inline: true},
		{name: "daemon", init: strings.Replace(rpcInitialize, `"id":"files"`, `"id":"files","host":"daemon"`, 1), reject: true},
		{name: "daemon extension", init: rpcInitialize, host: extension.HostDaemon, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := extension.New(extension.Metadata{Host: tc.host})
			var called atomic.Bool
			extension.RegisterRPC(ext, extension.RPC[rpcInput, bool]{
				Name:    "files.list",
				Version: 2,
				Execute: func(context.Context, rpcInput, *extension.RPCContext) (bool, error) {
					called.Store(true)
					return true, nil
				},
			})
			var w *wire
			if tc.inline {
				w = runtimeWire(t, ext, extension.RuntimeOptions{}, nil)
			} else {
				w = serveWire(t, ext)
			}
			w.send(tc.init)
			response := w.next()
			if tc.reject {
				require.Equal(t, jsonrpc.CodeInternalError, response.Error.Code)
			} else {
				require.Nil(t, response.Error)
				assert.NotContains(t, string(response.Result), "rpcMethods")
				assert.NotContains(t, string(response.Result), "files.list")
				// Reinitialization cannot repurpose a running agent process.
				w.send(rpcInitialize)
				second := w.next()
				require.Nil(t, second.Error)
				assert.NotContains(t, string(second.Result), "rpcMethods")
			}
			w.send(rpcRequest)
			require.NotNil(t, w.next().Error)
			assert.False(t, called.Load())
		})
	}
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
	w.send(rpcInitialize)
	require.Nil(t, w.next().Error)
	for _, req := range []string{
		strings.Replace(rpcRequest, "files.list", "other", 1),
		strings.Replace(rpcRequest, `"version":2`, `"version":1`, 1),
		strings.Replace(rpcRequest, `"input":{"path":"src"},`, "", 1),
		strings.Replace(rpcRequest, `{"path":"src"}`, `{}`, 1),
		strings.Replace(rpcRequest, `{"path":"src"}`, "null", 1),
		strings.Replace(rpcRequest, `"src"`, "42", 1),
		strings.Replace(rpcRequest, `"plugin":"files",`, "", 1),
	} {
		w.send(req)
		require.Equal(t, &jsonrpc.Error{Code: -32602, Message: "Invalid workspace RPC input"}, w.next().Error)
	}
	assert.Zero(t, calls.Load())
	for _, path := range []string{"error", "panic", "invalid", "marshal"} {
		w.send(strings.Replace(rpcRequest, "src", path, 1))
		require.Equal(t, &jsonrpc.Error{Code: -32603, Message: "Workspace RPC failed"}, w.next().Error)
	}
	w.send(rpcRequest)
	assert.Equal(t, "false", string(w.next().Result))
}

func TestWorkspaceRPCCancel(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	started := make(chan struct{})
	cancelled := make(chan error, 1)
	extension.RegisterRPC(ext, extension.RPC[*rpcInput, *rpcInput]{
		Name:    "files.list",
		Version: 2,
		Execute: func(ctx context.Context, in *rpcInput, _ *extension.RPCContext) (*rpcInput, error) {
			if in != nil {
				close(started)
				<-ctx.Done()
				cancelled <- ctx.Err()
			}
			return in, nil
		},
	})
	w := serveWire(t, ext)
	w.send(rpcInitialize)
	require.Nil(t, w.next().Error)
	w.send(rpcRequest)
	receive(t, started)
	w.send(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":2}}`)
	require.ErrorIs(t, receive(t, cancelled), context.Canceled)
	w.send(strings.NewReplacer(`"id":2`, `"id":3`, `{"path":"src"}`, "null").Replace(rpcRequest))
	response := w.next()
	assert.Equal(t, "3", string(response.ID))
	assert.Equal(t, "null", string(response.Result))
}

func TestWorkspaceRPCRegistration(t *testing.T) {
	ext := extension.New(extension.Metadata{})
	method := extension.RPC[rpcInput, bool]{
		Name:    "files.list",
		Version: 1,
		Execute: func(context.Context, rpcInput, *extension.RPCContext) (bool, error) { return true, nil },
	}
	extension.RegisterRPC(ext, method)
	for _, name := range []string{"", "1bad", "rpc.list", "files.*", strings.Repeat("x", 129), "files.list"} {
		invalid := method
		invalid.Name = name
		invalid.Version = 2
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
