package extensions

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"regexp"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	workspaceRPCMaxBytes = 1 << 20
	workspaceCancelGrace = 150 * time.Millisecond
)

var workspaceRPCName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,127}$`)

// WorkspaceRPCContext is the complete authority passed to an RPC handler.
// It does not inherit an agent's session, capabilities or tool context.
type WorkspaceRPCContext struct {
	CWD            string   `json:"cwd"`
	RunnerID       string   `json:"runnerId"`
	ConversationID string   `json:"conversationId,omitempty"`
	UserID         string   `json:"userId"`
	Roles          []string `json:"roles"`
	Plugin         string   `json:"plugin"`
}

type workspaceRegistration struct {
	Name         string          `json:"name"`
	Version      int             `json:"version"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema"`
}

type workspaceMethod struct {
	version int
	input   *jsonschema.Schema
	output  *jsonschema.Schema
}

// WorkspaceRPC owns a single non-restarting subprocess. Its owner serializes
// calls and must discard it on cancellation, transport or handler failure.
type WorkspaceRPC struct {
	process *Process
	methods map[string]workspaceMethod
	caller  WorkspaceRPCContext
}

// Start starts only the resolved companion. Do not use Process.Initialize or
// the normal runtime: those permit reverse calls and register agent features.
func (s *WorkspaceExtension) Start(ctx context.Context, caller WorkspaceRPCContext) (*WorkspaceRPC, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := extensionDataDir(s.extension.ID)
	if err != nil {
		return nil, RPCUnavailable
	}
	caller.CWD = s.cwd
	p := &Process{
		Extension:    s.extension,
		workspaceCWD: s.cwd,
		workspaceRPC: true,
		host:         HostRunner,
		runtimeCtx:   context.Background(),
		closed:       true,
	}
	if err := p.start(); err != nil {
		return nil, RPCUnavailable
	}
	rpc := &WorkspaceRPC{process: p, caller: caller}
	if err := rpc.initialize(ctx, dir, s.config); err != nil {
		rpc.Close()
		return nil, err
	}
	return rpc, nil
}

func (r *WorkspaceRPC) initialize(ctx context.Context, dir string, config map[string]any) error {
	if config == nil {
		config = map[string]any{}
	}
	params := initializeParams{
		ProtocolVersion: protocolVersion,
		Kodelet:         map[string]any{"version": "dev"},
		Extension: initializeExtensionInfo{
			ID:       r.process.Extension.ID,
			RunnerID: r.caller.RunnerID,
			CWD:      r.caller.CWD,
			DataDir:  dir,
			Config:   config,
		},
		Capabilities: map[string]any{"workspaceRpc": map[string]int{"version": 1}},
	}
	raw, err := r.exchange(ctx, "extension.initialize", params)
	if err != nil {
		if errors.Is(err, RPCInvalidInput) {
			return RPCIncompatible
		}
		return err
	}
	var registration struct {
		Host       Host                    `json:"host"`
		RPCMethods []workspaceRegistration `json:"rpcMethods"`
	}
	if err := jsonv2.Unmarshal(raw, &registration); err != nil ||
		(registration.Host != "" && registration.Host != HostRunner) || len(registration.RPCMethods) == 0 {
		return RPCIncompatible
	}
	r.methods = make(map[string]workspaceMethod, len(registration.RPCMethods))
	for _, m := range registration.RPCMethods {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, duplicate := r.methods[m.Name]
		if duplicate || !workspaceRPCName.MatchString(m.Name) || strings.HasPrefix(m.Name, "rpc.") || m.Version <= 0 {
			return RPCIncompatible
		}
		input, err := workspaceSchema(m.InputSchema)
		if err != nil {
			return RPCIncompatible
		}
		output, err := workspaceSchema(m.OutputSchema)
		if err != nil {
			return RPCIncompatible
		}
		r.methods[m.Name] = workspaceMethod{version: m.Version, input: input, output: output}
	}
	return nil
}

func workspaceSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseLoader(nil) // Permit local references, never fetch files or URLs.
	const location = "urn:kodelet:workspace-rpc"
	if err := compiler.AddResource(location, doc); err != nil {
		return nil, err
	}
	return compiler.Compile(location)
}

func matchesWorkspaceSchema(raw json.RawMessage, schema *jsonschema.Schema) bool {
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	return err == nil && schema.Validate(value) == nil
}

// Call validates both directions without converting JSON numbers or wrapping
// successful values in the tool-result format.
func (r *WorkspaceRPC) Call(ctx context.Context, name string, version int, input json.RawMessage) (json.RawMessage, error) {
	m, ok := r.methods[name]
	if !ok || version != m.version {
		return nil, RPCIncompatible
	}
	if len(input) > workspaceRPCMaxBytes {
		return nil, RPCTooLarge
	}
	if !matchesWorkspaceSchema(input, m.input) {
		return nil, RPCInvalidInput
	}
	params := struct {
		Name    string              `json:"name"`
		Version int                 `json:"version"`
		Input   json.RawMessage     `json:"input"`
		Context WorkspaceRPCContext `json:"context"`
	}{name, version, input, r.caller}
	raw, err := r.exchange(ctx, "extension.rpc.execute", params)
	if err != nil {
		return nil, err
	}
	if !matchesWorkspaceSchema(raw, m.output) {
		return nil, RPCFailed
	}
	return raw, nil
}

func (r *WorkspaceRPC) exchange(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A synchronous pipe write (including $/cancelRequest) can block if the
	// extension stops reading. Kill its process group after a short grace.
	stop := context.AfterFunc(ctx, func() {
		time.Sleep(workspaceCancelGrace)
		r.Close()
	})
	defer stop()
	var raw json.RawMessage
	err := r.process.client.callWithHostHandler(ctx, method, params, &raw, nil)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if errors.Is(err, RPCTooLarge) || errors.Is(err, RPCInvalidInput) {
			return nil, err
		}
		return nil, RPCFailed
	}
	return raw, nil
}

func readWorkspaceResponse(reader *bufio.Reader) (rpcIncomingMessage, error) {
	raw, err := readFrameLimited(reader, workspaceRPCMaxBytes)
	if err != nil {
		return rpcIncomingMessage{}, err
	}
	var msg rpcIncomingMessage
	if err := jsonv2.Unmarshal(raw, &msg); err != nil || msg.JSONRPC != "2.0" ||
		msg.Method != "" || (len(msg.Result) == 0) == (msg.Error == nil) {
		return rpcIncomingMessage{}, RPCFailed
	}
	return msg, nil
}

// Alive reports whether this generation can still accept a call.
func (r *WorkspaceRPC) Alive() bool {
	r.process.mu.Lock()
	defer r.process.mu.Unlock()
	return !r.process.closed
}

// Close releases the entire companion process group, including on failed startup.
func (r *WorkspaceRPC) Close() {
	_ = r.process.Close()
}
