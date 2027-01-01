package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/jingkaihe/kodelet/sdk/go/internal/jsonrpc"
)

// RPC is a runner-only method for a web plugin. Version is a positive contract
// version, independent of the extension release and transport protocol.
type RPC[In, Out any] struct {
	Name    string
	Version int
	// Both schemas are inferred unless overridden. Overrides are also validated.
	InputSchema  map[string]any
	OutputSchema map[string]any
	Execute      func(context.Context, In, *RPCContext) (Out, error)
}

// RPCContext contains the runner-resolved workspace and caller, not an agent
// session. ConversationID is empty for a draft.
type RPCContext struct {
	CWD            string   `json:"cwd"`
	RunnerID       string   `json:"runnerId"`
	ConversationID string   `json:"conversationId,omitempty"`
	UserID         string   `json:"userId"`
	Roles          []string `json:"roles"`
	Plugin         string   `json:"plugin"`
	config         map[string]any
}

// Config returns the trusted extension configuration from initialization.
// Treat the result as read-only.
func (c *RPCContext) Config() map[string]any { return c.config }

// RPCDeclaration describes a method to the dedicated runner RPC host.
type RPCDeclaration struct {
	Name         string         `json:"name"`
	Version      int            `json:"version"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema"`
}

type registeredRPC struct {
	declaration RPCDeclaration
	execute     func(context.Context, json.RawMessage, *RPCContext) (json.RawMessage, error)
}

var (
	rpcNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,127}$`)
	errRPCInput    = &RPCError{Code: jsonrpc.CodeInvalidParams, Message: "Invalid workspace RPC input"}
	errRPCFailed   = &RPCError{Code: jsonrpc.CodeInternalError, Message: "Workspace RPC failed"}
)

// RegisterRPC registers a method on an installed runner extension, not a tool.
// Invalid schemas, invalid registrations and duplicate names panic.
func RegisterRPC[In, Out any](e *Extension, method RPC[In, Out]) {
	if !rpcNamePattern.MatchString(method.Name) || strings.HasPrefix(method.Name, "rpc.") {
		panic("extension: invalid RPC method name: " + method.Name)
	}
	if method.Version <= 0 || method.Execute == nil {
		panic("extension: RPC requires a positive version and Execute handler: " + method.Name)
	}
	input := rpcSchema(method.Name, "input", reflect.TypeFor[In](), method.InputSchema)
	output := rpcSchema(method.Name, "output", reflect.TypeFor[Out](), method.OutputSchema)
	handler := method.Execute
	registered := registeredRPC{
		declaration: RPCDeclaration{
			Name:         method.Name,
			Version:      method.Version,
			InputSchema:  input.document,
			OutputSchema: output.document,
		},
		execute: func(ctx context.Context, raw json.RawMessage, rc *RPCContext) (json.RawMessage, error) {
			var in In
			if input.validateJSON(raw) != nil || json.Unmarshal(raw, &in) != nil {
				return nil, errRPCInput
			}
			if ctx.Err() != nil {
				return nil, errRPCFailed
			}
			out, err := handler(ctx, in, rc)
			if err != nil {
				return nil, errRPCFailed
			}
			data, err := json.Marshal(out)
			if err != nil || output.validateJSON(data) != nil {
				return nil, errRPCFailed
			}
			return data, nil
		},
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if slices.ContainsFunc(e.rpcMethods, func(m registeredRPC) bool { return m.declaration.Name == method.Name }) {
		panic("extension: duplicate RPC registration: " + method.Name)
	}
	e.rpcMethods = append(e.rpcMethods, registered)
}

func rpcSchema(name, direction string, t reflect.Type, override map[string]any) *inputSchema {
	var schema *inputSchema
	var err error
	if override == nil {
		schema, err = inferSchema(t, false)
	} else {
		schema, err = newValidatedSchema(mustCloneMap(override))
	}
	if err != nil {
		panic(fmt.Sprintf("extension: RPC %q %s schema: %v", name, direction, err))
	}
	return schema
}

// A dedicated connection can dispatch only the methods it advertised.
type workspaceRPC struct {
	methods []registeredRPC
	config  map[string]any
}

func (r *Runtime) initializeWorkspaceRPC(ctx context.Context, params InitializeParams) (json.RawMessage, error) {
	if host := params.Extension.Host; host != "" && host != HostRunner {
		return nil, errRPCFailed
	}
	e := r.ext
	if err := e.runInitHooks(ctx, params); err != nil {
		return nil, errRPCFailed
	}
	e.mu.RLock()
	metadata := e.metadata
	methods := slices.Clone(e.rpcMethods)
	e.mu.RUnlock()
	if metadata.Host != "" && metadata.Host != HostRunner {
		return nil, errRPCFailed
	}
	result := InitializeResult{Name: metadata.Name, Version: metadata.Version, Host: metadata.Host}
	if result.Name == "" {
		result.Name = params.Extension.ID
	}
	for _, method := range methods {
		result.RPCMethods = append(result.RPCMethods, method.declaration)
	}
	r.mu.Lock()
	r.rpc = &workspaceRPC{methods: methods, config: params.Extension.Config}
	r.mu.Unlock()
	return json.Marshal(result)
}

func (rpc *workspaceRPC) dispatch(ctx context.Context, msg jsonrpc.Message) (json.RawMessage, error) {
	if msg.Method != "extension.rpc.execute" {
		return nil, &RPCError{Code: jsonrpc.CodeMethodNotFound, Message: "Unknown JSON-RPC method"}
	}
	var params struct {
		Name    string          `json:"name"`
		Version int             `json:"version"`
		Input   json.RawMessage `json:"input"`
		Context RPCContext      `json:"context"`
	}
	if json.Unmarshal(msg.Params, &params) != nil || len(params.Input) == 0 {
		return nil, errRPCInput
	}
	rc := &params.Context
	if rc.CWD == "" || rc.RunnerID == "" || rc.UserID == "" || rc.Roles == nil || rc.Plugin == "" {
		return nil, errRPCInput
	}
	rc.config = rpc.config
	for _, method := range rpc.methods {
		if method.declaration.Name == params.Name && method.declaration.Version == params.Version {
			return method.execute(ctx, params.Input, rc)
		}
	}
	return nil, errRPCInput
}
