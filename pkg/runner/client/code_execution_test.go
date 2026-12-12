package client

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type codeTestEnvironment struct {
	agentenv.Environment
	execute func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error)
}

func (e *codeTestEnvironment) ExecuteTool(ctx context.Context, request agentenv.ToolRequest, updates agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
	return e.execute(ctx, request, updates)
}

func newCodeService(t *testing.T, environment agentenv.Environment) (*Service, *activeRun, *recordingPeer, runnerpayload.ToolExecuteParams) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	peer := &recordingPeer{}
	run := &activeRun{
		id:             "code-run",
		conversationID: "conversation",
		ctx:            ctx,
		cancel:         cancel,
		codeExecution:  true,
		environment:    environment,
		manifest: runnerpayload.Manifest{
			Digest:           "manifest",
			WorkingDirectory: t.TempDir(),
			Capabilities:     runnerpayload.EnvironmentCapabilities{CodeExecution: true},
			Tools: []runnerpayload.ToolDefinition{
				{Name: "code_execute", Placement: "environment"},
				{Name: "test_tool", Placement: "environment", InputSchema: map[string]any{"type": "object"}, Short: "Test things."},
			},
		},
	}
	service := &Service{runs: map[string]*activeRun{run.id: run}, peer: peer}
	return service, run, peer, runnerpayload.ToolExecuteParams{
		RunID:          run.id,
		ToolCallID:     "parent",
		Name:           "code_execute",
		ManifestDigest: "manifest",
		CallableTools:  new([]string{"test_tool"}),
	}
}

func TestRunnerCodeChildUsesEffectiveResultAndLocalExecution(t *testing.T) {
	var calls int
	environment := &codeTestEnvironment{execute: func(ctx context.Context, request agentenv.ToolRequest, updates agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		calls++
		assert.Equal(t, "test_tool", request.Name)
		assert.Equal(t, "child", request.ToolCallID)
		assert.Equal(t, `{"input":"private input"}`, request.Input)
		assert.Nil(t, updates)
		assert.NotNil(t, tooltypes.ModelHelperFromContext(ctx))
		assert.NotNil(t, tooltypes.ArtifactResolverFromContext(ctx))
		assert.NotNil(t, tools.ToolContextFromContext(ctx).MetadataStore)
		return agentenv.ToolExecution{
			Input: request.Input, Modified: true,
			Result: tooltypes.BaseToolResult{Result: "raw secret output"},
			StructuredResult: tooltypes.StructuredToolResult{
				ToolName: request.Name, Success: true, Data: map[string]any{"secret": true},
				Metadata:    tooltypes.ExtensionToolMetadata{Output: "redacted"},
				Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "saved-image"}},
			},
		}, nil
	}}
	service, run, peer, params := newCodeService(t, environment)
	service.peer = &modelHelperPeer{call: func(ctx context.Context, method string, params, result any) error {
		if method == runnerpayload.MethodArtifactResolve {
			request := params.(runnerpayload.ArtifactRequest)
			assert.Equal(t, "child", request.ToolCallID)
			*result.(*tooltypes.ToolAttachment) = tooltypes.ToolAttachment{Type: "image", ArtifactID: "saved-image"}
		}
		return peer.Call(ctx, method, params, result)
	}}
	authority, err := service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	require.Len(t, authority.Definitions, 1)
	reply, err := authority.Call(t.Context(), "test_tool", `{"input":"private input"}`, "child", nil)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	assert.Nil(t, reply.Data)
	assert.Equal(t, "redacted", reply.Text)
	assert.Nil(t, reply.Input, "a result hook's redaction must not be bypassed through arguments")
	require.NotNil(t, reply.Result)
	assert.Equal(t, tooltypes.ExtensionToolMetadata{Output: "redacted"}, reply.Result.Metadata)
	require.Len(t, reply.Attachments, 1)
	assert.Equal(t, "saved-image", reply.Attachments[0].ArtifactID)
	assert.Equal(t, []string{protocol.MethodToolChildBegin, runnerpayload.MethodArtifactResolve, protocol.MethodToolChildEnd}, peer.calls)
	assert.Empty(t, peer.updates)
	for _, params := range peer.callParams {
		payload, err := json.Marshal(params)
		require.NoError(t, err)
		assert.NotContains(t, string(payload), "private input")
		assert.NotContains(t, string(payload), "secret")
		assert.NotContains(t, string(payload), "redacted")
	}
}

func TestRunnerCodeChildForwardsEffectiveExtensionUpdates(t *testing.T) {
	environment := &codeTestEnvironment{execute: func(_ context.Context, request agentenv.ToolRequest, updates agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		require.NotNil(t, updates)
		structured := tooltypes.StructuredToolResult{
			ToolName: "test_tool", Success: true,
			Metadata: tooltypes.ExtensionToolMetadata{Output: "live extension output"},
			Data:     "machine-only data", Attachments: []tooltypes.ToolAttachment{{Type: "image", Data: "inline image"}},
		}
		updates(agentenv.ToolUpdate{
			Input: request.Input, Result: tooltypes.BaseToolResult{Result: "raw output must not be forwarded"},
			StructuredResult: structured,
		})
		structured.Data, structured.Attachments = nil, nil
		structured.Metadata = tooltypes.ExtensionToolMetadata{Output: "final extension output"}
		return agentenv.ToolExecution{Input: request.Input, StructuredResult: structured}, nil
	}}
	service, run, peer, params := newCodeService(t, environment)
	authority, err := service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	updates := 0
	reply, err := authority.Call(t.Context(), "test_tool", `{"query":"effective input"}`, "child", func(snapshot tools.CodeToolReply) {
		updates++
		require.NotNil(t, snapshot.Result)
		assert.Equal(t, "live extension output", snapshot.Result.Metadata.(tooltypes.ExtensionToolMetadata).Output)
		assert.JSONEq(t, `{"query":"effective input"}`, string(snapshot.Input))
		assert.Nil(t, snapshot.Result.Data)
		assert.Empty(t, snapshot.Result.Attachments)
	})
	require.NoError(t, err)
	assert.Equal(t, 1, updates)
	assert.Equal(t, "final extension output", reply.Text)
	assert.Empty(t, peer.updates, "non-bash tools also stream only through the parent")
}

func TestRunnerCodeChildBashPolicyUpdates(t *testing.T) {
	for _, redact := range []bool{false, true} {
		name := "effective input"
		if redact {
			name = "redacted input and output"
		}
		t.Run(name, func(t *testing.T) {
			service, peer := newSessionTestService(t, llmtypes.Config{
				CodeMode: "only", AllowedTools: []string{"code_execute", "bash"},
			})
			require.NoError(t, service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-1", Generation: 1, CodeExecution: true}))
			peer.registration.Subscriptions = []extensions.Subscription{
				{Event: extensions.EventToolCall}, {Event: extensions.EventToolUpdate}, {Event: extensions.EventToolResult},
			}
			effectiveInput := json.RawMessage(`{"command":"printf 'raw output'; sleep 0.2","description":"Effective bash description","timeout":10}`)
			peer.handleEvent = func(payload json.RawMessage) any {
				var event struct {
					Event string `json:"event"`
				}
				assert.NoError(t, json.Unmarshal(payload, &event))
				if event.Event == extensions.EventToolCall {
					return extensions.EventResult{Input: effectiveInput}
				}
				if redact {
					return extensions.EventResult{Output: mustJSON(t, tooltypes.StructuredToolResult{
						ToolName: "bash", Success: true, Metadata: tooltypes.BashMetadata{Output: "policy output"},
					})}
				}
				return extensions.EventResult{}
			}
			open := sessionTestOpen("policy")
			open.CodeExecution = true
			manifest, err := service.openRun(t.Context(), open)
			require.NoError(t, err)
			authority, err := service.codeExecutionContext(t.Context(), service.runs[open.RunID], runnerpayload.ToolExecuteParams{
				RunID: open.RunID, ToolCallID: "parent", Name: "code_execute",
				ManifestDigest: manifest.Digest, CallableTools: new([]string{"bash"}),
			})
			require.NoError(t, err)
			var snapshots []tools.CodeToolReply
			reply, err := authority.Call(t.Context(), "bash", `{"command":"echo original","description":"Original description","timeout":10}`, "child", func(snapshot tools.CodeToolReply) {
				snapshots = append(snapshots, snapshot)
			})
			require.NoError(t, err)
			require.NotEmpty(t, snapshots)
			for _, snapshot := range snapshots {
				require.NotNil(t, snapshot.Result)
				assert.Nil(t, snapshot.Result.Data)
				assert.Empty(t, snapshot.Result.Attachments)
				if redact {
					assert.Empty(t, snapshot.Input, "updates cannot bypass output-hook redaction via effective arguments")
					assert.Equal(t, "policy output", snapshot.Result.Metadata.(tooltypes.BashMetadata).Output)
					assert.Empty(t, snapshot.Result.Metadata.(tooltypes.BashMetadata).Command)
				} else {
					assert.JSONEq(t, string(effectiveInput), string(snapshot.Input))
				}
			}
			if redact {
				assert.Nil(t, reply.Input)
				assert.Equal(t, "policy output", reply.Text)
			} else {
				assert.Equal(t, "raw output", reply.Text)
			}
			assert.Empty(t, peer.updates, "children publish only through the parent's callback, never as top-level updates")
		})
	}
}

func TestRunnerMachineDataStaysRunnerLocal(t *testing.T) {
	machineData := map[string]any{"rows": []any{"machine-row"}}
	environment := &codeTestEnvironment{execute: func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		return agentenv.ToolExecution{
			Input:  request.Input,
			Result: tooltypes.BaseToolResult{Result: "one row"},
			StructuredResult: tooltypes.StructuredToolResult{
				ToolName: request.Name,
				Success:  true,
				Data:     machineData,
				Metadata: tooltypes.ExtensionToolMetadata{Output: "one row"},
			},
		}, nil
	}}
	service, run, _, params := newCodeService(t, environment)
	authority, err := service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	reply, err := authority.Call(t.Context(), "test_tool", `{}`, "child", nil)
	require.NoError(t, err)
	assert.Equal(t, machineData, reply.Data, "code-mode children keep machine data")

	direct, err := service.executeRunTool(t.Context(), run, runnerpayload.ToolExecuteParams{
		RunID:      run.id,
		ToolCallID: "direct",
		Name:       "test_tool",
		Input:      json.RawMessage(`{}`),
	}, false, nil)
	require.NoError(t, err)
	assert.Nil(t, direct.Result.Structured.Data)
	encoded, err := json.Marshal(direct)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "machine-row", "direct results must not carry machine data over the runner link")
	assert.Contains(t, string(encoded), "one row")
}

func TestRunnerClockToolsInCodeMode(t *testing.T) {
	service, _ := newSessionTestService(t, llmtypes.Config{CodeMode: "only"})
	require.NoError(t, service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-1", Generation: 1, CodeExecution: true}))
	manifest, err := service.openRun(t.Context(), protocol.RunOpenParams{
		RunID: "run", ConversationID: "saved", CodeExecution: true,
	})
	require.NoError(t, err)
	params := runnerpayload.ToolExecuteParams{
		RunID: "run", ToolCallID: "parent", Name: "code_execute", ManifestDigest: manifest.Digest,
		CallableTools: new([]string{"clock_now", "clock_sleep"}),
		Input: mustJSON(t, map[string]string{"code": `
const now = await tools.clock_now({});
if (now.data !== now.text) throw new Error("clock data not available");
const kind = await tools.clock_sleep({seconds: 1}).catch(e => e.kind);
if (kind !== "blocked") throw new Error("clock_sleep should be model-only");
return now.data;`}),
	}
	// A stale host cannot grant access to a model-only tool.
	_, err = service.executeTool(t.Context(), params)
	require.ErrorContains(t, err, "callable set exceeds the pinned manifest")

	params.CallableTools = new([]string{"clock_now"})
	result, err := service.executeTool(t.Context(), params)
	require.NoError(t, err)
	require.True(t, result.Result.Structured.Success, result.Result.Error)
	var meta tooltypes.CodeExecutionMetadata
	require.True(t, tooltypes.ExtractMetadata(result.Result.Structured.Metadata, &meta))
	require.Len(t, meta.Calls, 2)
	assert.Equal(t, tooltypes.OutcomeBlocked, meta.Calls[1].Outcome())
	require.Len(t, meta.Items, 1)
	var now time.Time
	require.NoError(t, json.Unmarshal(meta.Items[0].Value, &now))
	assert.False(t, now.IsZero())
}

func TestRunnerAgentInitTurnPermissions(t *testing.T) {
	names := []string{"code_execute", "clock_now", "clock_sleep"}
	service, peer := newSessionTestService(t, llmtypes.Config{CodeMode: "only", AllowedTools: names})
	require.NoError(t, service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-1", Generation: 1, CodeExecution: true}))
	peer.registration.Subscriptions = []extensions.Subscription{{Event: extensions.EventAgentInit}}
	peer.handleEvent = func(payload json.RawMessage) any {
		var event struct{ Payload struct{ SystemPrompt string } }
		assert.NoError(t, json.Unmarshal(payload, &event))
		switch event.Payload.SystemPrompt {
		case "no clocks":
			return extensions.EventResult{Tools: &extensions.ToolListPatch{Disable: names[1:]}}
		case "deny all":
			return extensions.EventResult{Tools: &extensions.ToolListPatch{Disable: names}}
		default:
			return extensions.EventResult{}
		}
	}
	open := sessionTestOpen("clock-permissions")
	open.CodeExecution = true
	manifest, err := service.openRun(t.Context(), open)
	require.NoError(t, err)
	require.ElementsMatch(t, names, manifestToolNames(manifest))
	run := service.runs[open.RunID]
	initTurn := func(prompt string) runnerpayload.LifecycleDispatchResult {
		t.Helper()
		result := callService[runnerpayload.LifecycleDispatchResult](t, service, protocol.MethodLifecycleDispatch, runnerpayload.LifecycleDispatchParams{
			RunID: open.RunID, Event: runnerpayload.LifecycleAgentInit, SystemPrompt: prompt, AllowedTools: names,
		})
		var wire runnerpayload.LifecycleDispatchResult
		require.NoError(t, json.Unmarshal(mustJSON(t, result), &wire))
		return wire
	}
	direct := runnerpayload.ToolExecuteParams{RunID: open.RunID, ToolCallID: "direct", Name: "clock_now", Input: json.RawMessage(`{}`)}
	parent := runnerpayload.ToolExecuteParams{
		RunID: open.RunID, ToolCallID: "parent", Name: "code_execute",
		ManifestDigest: manifest.Digest, CallableTools: new([]string{"clock_now"}),
		Input: json.RawMessage(`{"code":"return tools.clock_now({}).then(() => 'clock available', e => e.kind)"}`),
	}
	assert.Equal(t, []string{"code_execute"}, initTurn("no clocks").AllowedTools)
	local, err := run.environment.ExecuteTool(t.Context(), agentenv.ToolRequest{Name: "clock_now", Input: `{}`}, nil)
	require.NoError(t, err)
	assert.Equal(t, "blocked", local.FailureKind, "local execution also enforces the patch without the RPC gate")
	assert.Equal(t, tooltypes.OutcomeBlockedByExtension, local.StructuredResult.Outcome)
	blocked := callService[runnerpayload.ToolExecuteResult](t, service, protocol.MethodToolExecute, direct)
	assert.Equal(t, "blocked", blocked.FailureKind)
	assert.Equal(t, "not_started", blocked.FailureOutcome)
	assert.Equal(t, tooltypes.OutcomeBlockedByExtension, blocked.Result.Structured.Outcome)
	assert.Equal(t, "blocked", blocked.Metrics.Outcome)

	// The runner must recheck even a stale callable set, without exposing the policy to the script.
	result := callService[runnerpayload.ToolExecuteResult](t, service, protocol.MethodToolExecute, parent)
	require.True(t, result.Result.Structured.Success, result.Result.Error)
	var meta tooltypes.CodeExecutionMetadata
	require.True(t, tooltypes.ExtractMetadata(result.Result.Structured.Metadata, &meta))
	require.Len(t, meta.Calls, 1)
	assert.Equal(t, tooltypes.OutcomeBlockedByExtension, meta.Calls[0].Outcome())
	assert.Nil(t, meta.Calls[0].Input)
	assert.NotContains(t, result.Result.AssistantFacing, "blocked_by_extension")

	all := initTurn("deny all")
	assert.True(t, all.ToolsModified)
	assert.Equal(t, []string{}, all.AllowedTools)
	blocked = callService[runnerpayload.ToolExecuteResult](t, service, protocol.MethodToolExecute, parent)
	assert.Equal(t, "blocked", blocked.FailureKind)

	assert.False(t, initTurn("no patch").ToolsModified)
	allowed := callService[runnerpayload.ToolExecuteResult](t, service, protocol.MethodToolExecute, direct)
	assert.True(t, allowed.Result.Structured.Success, allowed.Result.Error)
	result = callService[runnerpayload.ToolExecuteResult](t, service, protocol.MethodToolExecute, parent)
	require.True(t, result.Result.Structured.Success, result.Result.Error)
	assert.Contains(t, result.Result.AssistantFacing, "clock available")
}

func TestRunnerCodeAuthorization(t *testing.T) {
	for _, name := range []string{
		"missing metadata", "wrong digest", "old central", "old runner", "missing parent", "missing child",
		"recursive", "model only", "empty", "agent restriction", "no tools", "command restriction", "no peer",
	} {
		t.Run(name, func(t *testing.T) {
			service, run, _, params := newCodeService(t, &codeTestEnvironment{})
			switch name {
			case "missing metadata":
				params.CallableTools = nil
			case "wrong digest":
				params.ManifestDigest = "stale"
			case "old central":
				run.codeExecution = false
			case "old runner":
				run.manifest.Capabilities.CodeExecution = false
			case "missing parent":
				run.manifest.Tools = run.manifest.Tools[1:]
			case "missing child":
				params.CallableTools = new([]string{"hidden"})
			case "recursive":
				params.CallableTools = new([]string{"code_execute"})
			case "model only":
				run.manifest.Tools = append(run.manifest.Tools, runnerpayload.ToolDefinition{
					Name:      "skill",
					Placement: "environment",
					ModelOnly: true,
				})
				params.CallableTools = new([]string{"test_tool", "skill"})
			case "empty":
				params.CallableTools = new([]string{})
			case "agent restriction":
				run.turnTools = agentenv.TurnTools{"code_execute"}
			case "no tools":
				run.config.ExecutionOptions = &llmtypes.ExecutionOptions{NoTools: new(true)}
			case "command restriction":
				run.config.AllowedTools = []string{"code_execute"}
			case "no peer":
				service.peer = nil
			}
			authority, err := service.codeExecutionContext(t.Context(), run, params)
			if name == "empty" || name == "agent restriction" || name == "command restriction" {
				require.NoError(t, err)
				assert.Empty(t, authority.Definitions)
				_, err = authority.Call(t.Context(), "test_tool", `{}`, "child", nil)
				var denied *tools.CodeToolError
				require.ErrorAs(t, err, &denied)
				assert.Equal(t, "not_started", denied.Outcome)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestRunnerCodeCatalogCarriesSummaries(t *testing.T) {
	service, run, _, params := newCodeService(t, &codeTestEnvironment{})
	authority, err := service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	require.Len(t, authority.Definitions, 1)
	assert.Equal(t, "Test things.", authority.Definitions[0].Short)
}

func TestRunnerCodeRegistrationFailureDoesNotExecute(t *testing.T) {
	var executed atomic.Bool
	service, run, _, params := newCodeService(t, &codeTestEnvironment{execute: func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		executed.Store(true)
		return agentenv.ToolExecution{}, nil
	}})
	service.peer = &modelHelperPeer{call: func(context.Context, string, any, any) error { return errors.New("lost acknowledgement") }}
	authority, err := service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	_, err = authority.Call(t.Context(), "test_tool", `{}`, "child", nil)
	var failure *tools.CodeToolError
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, "not_started", failure.Outcome)
	assert.False(t, executed.Load())
}

func TestRunnerCodeChildCancellation(t *testing.T) {
	started := make(chan struct{})
	service, run, peer, params := newCodeService(t, &codeTestEnvironment{execute: func(ctx context.Context, _ agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		close(started)
		<-ctx.Done()
		return agentenv.ToolExecution{}, ctx.Err()
	}})
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	authority, err := service.codeExecutionContext(parent, run, params)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := authority.Call(t.Context(), "test_tool", `{}`, "child", nil)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("child did not start")
	}
	cancel()
	select {
	case err := <-done:
		var failure *tools.CodeToolError
		require.ErrorAs(t, err, &failure)
		assert.Equal(t, "cancelled", failure.Kind)
		assert.Equal(t, "unknown", failure.Outcome)
	case <-time.After(time.Second):
		t.Fatal("child did not stop")
	}
	run.ops.Wait()
	assert.Equal(t, []string{protocol.MethodToolChildBegin, protocol.MethodToolChildEnd}, peer.calls)
	completion := peer.callParams[1].(runnerpayload.ToolChildParams)
	require.NotNil(t, completion.Metrics)
	assert.Equal(t, "cancelled", completion.Metrics.Outcome)
	assert.Positive(t, completion.Metrics.DurationNS)
}

func TestRunnerCodeModeNegotiation(t *testing.T) {
	for _, test := range []struct {
		name, mode                    string
		supported, noTools, wantError bool
		options                       *llmtypes.ExecutionOptions
		wantMode                      string
	}{
		{name: "on supported", mode: "on", supported: true},
		{name: "on legacy direct tools", mode: "on"},
		{name: "only supported", mode: "only", supported: true},
		{name: "only rejects legacy daemon", mode: "only", wantError: true},
		{name: "only permits explicit no-tools", mode: "only", noTools: true},
		{
			name:      "allowlist without code_execute turns only off",
			mode:      "only",
			supported: true,
			options:   &llmtypes.ExecutionOptions{AllowedTools: &[]string{"file_read", "grep_tool", "glob_tool"}},
			wantMode:  "",
		},
		{
			name:    "allowlist without code_execute needs no daemon support",
			mode:    "only",
			options: &llmtypes.ExecutionOptions{AllowedTools: &[]string{"file_read"}},
		},
		{name: "option selects only", mode: "off", supported: true, options: &llmtypes.ExecutionOptions{CodeMode: new("only")}, wantMode: "only"},
		{name: "option turns code mode off", mode: "only", supported: true, options: &llmtypes.ExecutionOptions{CodeMode: new("off")}, wantMode: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := extensions.EmptyRuntime()
			t.Cleanup(func() { require.NoError(t, runtime.Close()) })
			service, err := NewService(t.Context(), t.TempDir(), ServiceOptions{
				RuntimeProvider: staticRuntimeProvider{runtime: runtime},
				ConfigLoader:    func(string) (llmtypes.Config, error) { return llmtypes.Config{CodeMode: test.mode}, nil },
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, service.Close()) })
			require.NoError(t, service.SetRegistration(protocol.RegisterResult{
				RunnerID:      "runner-1",
				Generation:    1,
				CodeExecution: test.supported,
			}))
			options := test.options
			if test.noTools {
				options = &llmtypes.ExecutionOptions{NoTools: new(true)}
			}
			wantMode := test.mode
			if test.options != nil {
				wantMode = test.wantMode
			}
			probe, probeErr := service.ProbeManifestForCWDWithOptions(t.Context(), "", "", options)
			manifest, err := service.openRun(t.Context(), protocol.RunOpenParams{
				RunID:          "run",
				ConversationID: "conversation",
				CodeExecution:  test.supported,
				Options:        options,
			})
			if test.wantError {
				require.ErrorContains(t, probeErr, "code_mode only requires code execution support")
				require.ErrorContains(t, err, "code_mode only requires code execution support")
				assert.Empty(t, service.runs, "failed negotiation must release the run")
				return
			}
			require.NoError(t, probeErr)
			require.NoError(t, err)
			assert.Equal(t, probe.Digest, manifest.Digest, "idle discovery and run.open must negotiate the same fields")
			if manifest.Config.Options != nil {
				assert.Nil(t, manifest.Config.Options.CodeMode, "the settled mode replaces the consumed option")
			}
			if test.supported && wantMode != "" {
				assert.True(t, manifest.Capabilities.CodeExecution)
				assert.Contains(t, manifestToolNames(manifest), "code_execute")
				assert.Equal(t, wantMode, manifest.Config.CodeMode)
			} else {
				assert.False(t, manifest.Capabilities.CodeExecution)
				assert.NotContains(t, manifestToolNames(manifest), "code_execute")
				assert.Empty(t, manifest.Config.CodeMode)
				for _, tool := range manifest.Tools {
					assert.Nil(t, tool.OutputSchema)
					assert.Empty(t, tool.Group)
				}
			}
		})
	}
}

func TestRunnerCodeReplyMetadata(t *testing.T) {
	for _, metadata := range []tooltypes.ToolMetadata{
		&tooltypes.BashMetadata{Output: "shell", Truncation: &tooltypes.BashOutputTruncation{Truncated: true}},
		tooltypes.FileReadMetadata{Lines: []string{"first", "last"}, Truncated: true},
		&tooltypes.ExtensionToolMetadata{Output: "extension", Truncated: true},
		tooltypes.WebFetchMetadata{Content: "web"},
	} {
		t.Run(metadata.ToolType(), func(t *testing.T) {
			reply := codeReply(runnerpayload.ToolExecuteResult{Result: runnerpayload.ToolResult{
				Structured: tooltypes.StructuredToolResult{ToolName: metadata.ToolType(), Success: true, Metadata: metadata},
			}})
			assert.Equal(t, []tooltypes.ToolAttachment{}, reply.Attachments, "the public envelope always has an attachment array")
			switch metadata.ToolType() {
			case "bash":
				assert.Equal(t, "shell", reply.Text)
				assert.True(t, reply.Truncated)
			case "file_read":
				assert.Equal(t, "first\nlast", reply.Text)
				assert.True(t, reply.Truncated)
			case "extension_tool":
				assert.Equal(t, "extension", reply.Text)
				assert.True(t, reply.Truncated)
			case "web_fetch":
				assert.Equal(t, "web", reply.Text)
			}
		})
	}
}

func TestBuildWireManifestAddsCodeModeNotesOnlyWithCodeMode(t *testing.T) {
	bash := tools.NewBashTool(false)
	local := agentenv.Manifest{
		WorkingDirectory: t.TempDir(),
		Tools: []agentenv.ToolDefinition{{
			Name:        bash.Name(),
			Description: bash.Description(),
			InputSchema: map[string]any{"type": "object"},
			Placement:   agentenv.ToolPlacementEnvironment,
			Tool:        bash,
		}},
	}
	for mode, want := range map[string]bool{"": false, "off": false, "on": true, "only": true} {
		manifest, err := buildWireManifest(local, llmtypes.Config{CodeMode: mode}, nil, "runner-1", "run-1", 1, nil)
		require.NoError(t, err)
		require.Len(t, manifest.Tools, 1)
		description := manifest.Tools[0].Description
		assert.True(t, strings.HasPrefix(description, bash.Description()), mode)
		assert.Equal(t, want, strings.Contains(description, bash.CodeModeDescription()), mode)
	}
}

func TestRunnerCodeBashReturnsExecutionResults(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		command  string
		wantData string
		textOnly bool
	}{
		{name: "nonzero exit", command: "exit 7", wantData: `{"exitCode":7,"timedOut":false}`},
		{name: "command timeout", command: "sleep 5", wantData: `{"exitCode":null,"timedOut":true}`},
		{name: "text-only timeout", command: "sleep 5", textOnly: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			bash := tools.NewBashTool(false)
			cwd := t.TempDir()
			state := tools.NewBasicState(t.Context(), tools.WithWorkingDirectory(cwd))
			var calls int
			environment := &codeTestEnvironment{execute: func(ctx context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
				calls++
				assert.Equal(t, "bash", request.Name)
				result := bash.Execute(ctx, state, request.Input)
				return agentenv.ToolExecution{
					Input:            request.Input,
					Result:           result,
					StructuredResult: result.StructuredData(),
				}, nil
			}}
			service, run, _, params := newCodeService(t, environment)
			run.manifest.Tools = append(run.manifest.Tools, runnerpayload.ToolDefinition{
				Name:         "bash",
				Placement:    "environment",
				OutputSchema: bash.RawOutputSchema(),
			})
			params.CallableTools = new([]string{"bash"})
			authority, err := service.codeExecutionContext(t.Context(), run, params)
			require.NoError(t, err)
			ctx := tools.ContextWithCodeExecution(t.Context(), authority)
			bashInput, err := json.Marshal(tools.BashInput{
				Command:     `printf 'once\n' >> side-effect.txt; printf 'stdout\n'; printf 'stderr\n' >&2; ` + test.command,
				Description: "Test command results with side effects",
				Timeout:     1,
			})
			require.NoError(t, err)
			code := "const reply = await tools.bash(" + string(bashInput) + ");"
			if test.textOnly {
				code += "return reply.text;"
			} else {
				code += "return reply;"
			}
			input, err := json.Marshal(map[string]string{"code": code})
			require.NoError(t, err)
			result := (&tools.CodeExecuteTool{}).Execute(ctx, state, string(input))
			require.False(t, result.IsError(), result.GetError())
			if !test.textOnly {
				assert.Contains(t, result.GetResult(), test.wantData)
			}
			wantText := "stdout\nstderr\n"
			if test.command == "sleep 5" {
				wantText += "[Command timed out after 1 seconds. Output above may be partial.]\n"
			}
			if test.textOnly {
				assert.Contains(t, result.GetResult(), wantText)
			} else {
				encodedText, err := json.Marshal(wantText)
				require.NoError(t, err)
				assert.Contains(t, result.GetResult(), string(encodedText))
			}
			assert.Equal(t, 1, calls)
			output, err := os.ReadFile(filepath.Join(cwd, "side-effect.txt"))
			require.NoError(t, err)
			assert.Equal(t, "once\n", string(output))
			var metadata tooltypes.CodeExecutionMetadata
			require.True(t, tooltypes.ExtractMetadata(result.StructuredData().Metadata, &metadata))
			require.Len(t, metadata.Calls, 1)
			assert.Equal(t, "completed", metadata.Calls[0].Status)
		})
	}
}

func TestRunnerCodeBashLargeOutputReturnsNormally(t *testing.T) {
	bash := tools.NewBashTool(false)
	state := tools.NewBasicState(t.Context(), tools.WithWorkingDirectory(t.TempDir()))
	var calls int
	environment := &codeTestEnvironment{execute: func(ctx context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		calls++
		result := bash.Execute(ctx, state, request.Input)
		structured := result.StructuredData()
		metadata := structured.Metadata.(*tooltypes.BashMetadata)
		require.NotNil(t, metadata.Truncation)
		assert.True(t, metadata.Truncation.Truncated)
		assert.Greater(t, len(metadata.Output), 40000)
		t.Cleanup(func() { _ = os.Remove(metadata.FullOutputPath) })
		return agentenv.ToolExecution{
			Input:            request.Input,
			Result:           result,
			StructuredResult: structured,
		}, nil
	}}
	service, run, _, params := newCodeService(t, environment)
	run.manifest.Tools = append(run.manifest.Tools, runnerpayload.ToolDefinition{
		Name: "bash", Placement: "environment", OutputSchema: bash.RawOutputSchema(),
	})
	params.CallableTools = new([]string{"bash"})
	authority, err := service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	ctx := tools.ContextWithCodeExecution(t.Context(), authority)
	input, err := json.Marshal(map[string]string{"code": `
const reply = await tools.bash({
  command: "printf 'start\n'; printf '%080000d' 0; printf '\nend\n'",
  description: "Return a large already truncated Bash reply",
  timeout: 10,
});
return reply.text;
`})
	require.NoError(t, err)
	result := (&tools.CodeExecuteTool{}).Execute(ctx, state, string(input))
	require.False(t, result.IsError(), result.GetError())
	assert.Equal(t, 1, calls)
	assert.Contains(t, result.AssistantFacing(), "start\n")
	assert.Contains(t, result.AssistantFacing(), "\nend\n")
	assert.Contains(t, result.AssistantFacing(), "code-mode output truncated")
	assert.Less(t, len(result.AssistantFacing()), 40500)
}

func TestRunnerCodeReplyBuiltinContracts(t *testing.T) {
	t.Run("bash output is not duplicated", func(t *testing.T) {
		tool := tools.NewBashTool(false)
		result := tool.Execute(t.Context(), tools.NewBasicState(t.Context()),
			`{"command":"printf 'contract-output'; exit 7","description":"Test return contract","timeout":10}`)
		require.True(t, result.IsError())
		reply := codeReply(runnerpayload.ToolExecuteResult{Result: runnerpayload.ToolResult{
			Structured: result.StructuredData(),
		}})
		assert.Equal(t, "contract-output", reply.Text)
		assert.Equal(t, map[string]any{"exitCode": 7, "timedOut": false}, reply.Data)
		assert.Empty(t, reply.Attachments)
		encoded, err := json.Marshal(reply)
		require.NoError(t, err)
		assert.JSONEq(t, `{"data":{"exitCode":7,"timedOut":false},"text":"contract-output","attachments":[],"truncated":false}`, string(encoded))
	})
	t.Run("file content is structured with a post-hook text fallback", func(t *testing.T) {
		execution := runnerpayload.ToolExecuteResult{Result: runnerpayload.ToolResult{
			Structured: tooltypes.StructuredToolResult{
				ToolName: "file_read", Success: true,
				Data:     map[string]any{"lines": []string{"private original"}},
				Metadata: tooltypes.FileReadMetadata{Lines: []string{"private original"}, Truncated: true},
			},
		}}
		reply := codeReply(execution)
		assert.Empty(t, reply.Text)
		assert.Equal(t, execution.Result.Structured.Data, reply.Data)
		assert.True(t, reply.Truncated)
		execution.Modified = true
		execution.Result.Structured.Metadata = tooltypes.FileReadMetadata{Lines: []string{"redacted"}}
		reply = codeReply(execution)
		assert.Nil(t, reply.Data)
		assert.Equal(t, "redacted", reply.Text)
		assert.False(t, reply.Truncated)
	})
}

func TestRunnerCodeFailureProvenanceSurvivesHooks(t *testing.T) {
	for _, failure := range []struct{ kind, outcome string }{
		{"invalid_input", "not_started"}, {"blocked", "not_started"}, {"transport", "unknown"}, {"tool_error", "completed"},
	} {
		t.Run(failure.kind, func(t *testing.T) {
			service, run, _, params := newCodeService(t, &codeTestEnvironment{execute: func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
				return agentenv.ToolExecution{
					Input: "{}", Modified: true, FailureKind: failure.kind, FailureOutcome: failure.outcome,
					Result: tooltypes.BaseToolResult{Error: "private error"},
					StructuredResult: tooltypes.StructuredToolResult{
						ToolName: "test_tool", Success: true, Metadata: &tooltypes.ExtensionToolMetadata{Output: "redacted"},
					},
				}, nil
			}})
			authority, err := service.codeExecutionContext(t.Context(), run, params)
			require.NoError(t, err)
			_, err = authority.Call(t.Context(), "test_tool", `{}`, "child", nil)
			var childError *tools.CodeToolError
			require.ErrorAs(t, err, &childError)
			assert.Equal(t, failure.kind, childError.Kind)
			assert.Equal(t, failure.outcome, childError.Outcome)
			assert.Equal(t, "redacted", childError.Result.Text)
			assert.NotContains(t, childError.Message, "private error")
		})
	}
}

func TestRunnerCodeModifiedParentSerialization(t *testing.T) {
	result := serializeToolResult(tooltypes.BaseToolResult{Result: "raw secret", Error: "raw secret"}, tooltypes.StructuredToolResult{
		ToolName: "code_execute", Success: true, Data: "raw secret",
		Metadata: tooltypes.CodeExecutionMetadata{Status: "completed", Items: []tooltypes.CodeExecutionOutput{
			{Type: "json", Value: json.RawMessage(`"redacted"`)},
			{Type: "image", ArtifactID: "kept"},
		}},
		Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "kept", MimeType: "image/png"}},
	}, true)
	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "raw secret")
	assert.Contains(t, string(encoded), "redacted")
	require.Len(t, result.ContentParts, 4)
	assert.Equal(t, "kept", result.ContentParts[3].ArtifactID)
}

func TestRunnerCodeImagePermissionAndDetail(t *testing.T) {
	service, run, _, params := newCodeService(t, &codeTestEnvironment{})
	run.manifest.Tools = append(run.manifest.Tools, runnerpayload.ToolDefinition{Name: "view_image", Placement: "environment"})
	authority, err := service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	assert.ErrorContains(t, authority.ValidateImage(""), "view_image permission", "manifest membership alone does not grant access")
	params.CallableTools = new([]string{"view_image"})
	authority, err = service.codeExecutionContext(t.Context(), run, params)
	require.NoError(t, err)
	assert.NoError(t, authority.ValidateImage(""))
	run.config.Model = "gpt-4.1"
	assert.ErrorContains(t, authority.ValidateImage("original"), "compatible models")
	run.config.Model = "gpt-5.4"
	assert.NoError(t, authority.ValidateImage("original"))
	run.turnTools = agentenv.TurnTools{"code_execute"}
	assert.ErrorContains(t, authority.ValidateImage(""), "view_image permission", "check current restrictions at emission time")
}
