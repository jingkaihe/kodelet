package client

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type executeFunc func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error)

type toolTestEnvironment struct {
	agentenv.Environment
	execute executeFunc
}

func (e *toolTestEnvironment) ExecuteTool(ctx context.Context, request agentenv.ToolRequest, updates agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
	return e.execute(ctx, request, updates)
}

// newToolService returns a runner with one active run, whose tools are answered
// by execute, and a call to one of them.
func newToolService(t *testing.T, execute executeFunc) (*Service, *activeRun, runnerpayload.ToolExecuteParams) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	run := &activeRun{
		id: "run", conversationID: "conversation", ctx: ctx, cancel: cancel,
		environment: &toolTestEnvironment{execute: execute},
		manifest:    runnerpayload.Manifest{WorkingDirectory: t.TempDir(), Tools: []runnerpayload.ToolDefinition{{Name: "test_tool"}}},
	}
	service := &Service{runs: map[string]*activeRun{run.id: run}, peer: &recordingPeer{}}
	return service, run, runnerpayload.ToolExecuteParams{RunID: run.id, ToolCallID: "call", Name: "test_tool", Input: json.RawMessage(`{"private":"input"}`)}
}

func TestScriptCallKeepsMachineData(t *testing.T) {
	structured := tooltypes.StructuredToolResult{
		ToolName: "test_tool", Success: true, Data: json.RawMessage(`{"id":9007199254740993}`),
		Metadata: tooltypes.ExtensionToolMetadata{Output: "one row"},
	}
	service, _, params := newToolService(t, func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		return agentenv.ToolExecution{Input: request.Input, Result: tooltypes.BaseToolResult{Result: "one row"}, StructuredResult: structured}, nil
	})
	for _, script := range []bool{true, false} {
		params.Script = script
		result, err := service.executeTool(t.Context(), params)
		require.NoError(t, err)
		encoded := string(mustJSON(t, result))
		assert.Equal(t, script, strings.Contains(encoded, "9007199254740993"), "only scripts receive machine data, and exactly")
		wantCopies := 3 // For the model, for display and in the details.
		if script {
			wantCopies = 1
		}
		assert.Equal(t, wantCopies, strings.Count(encoded, "one row"))
		var decoded runnerpayload.ToolExecuteResult
		require.NoError(t, json.Unmarshal([]byte(encoded), &decoded))
		if script {
			assert.Equal(t, map[string]any{"id": json.Number("9007199254740993")}, decoded.Result.Structured.Data)
		}
	}
}

func TestScriptCallReturnsWhatHooksAccepted(t *testing.T) {
	service, _, params := newToolService(t, func(ctx context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		assert.NotNil(t, tooltypes.ModelHelperFromContext(ctx))
		assert.NotNil(t, tools.ToolContextFromContext(ctx).MetadataStore)
		return agentenv.ToolExecution{
			Input: request.Input, Modified: true, FailureKind: "transport", FailureOutcome: "unknown",
			Result: tooltypes.BaseToolResult{Result: "raw secret", Error: "raw secret"},
			StructuredResult: tooltypes.StructuredToolResult{
				ToolName: request.Name, Success: true, Metadata: tooltypes.ExtensionToolMetadata{Output: "redacted"},
				Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "saved-image"}},
			},
		}, nil
	})
	service.peer = &modelHelperPeer{call: func(_ context.Context, method string, params, result any) error {
		assert.Equal(t, runnerpayload.MethodArtifactResolve, method)
		assert.Equal(t, "call", params.(runnerpayload.ArtifactRequest).ToolCallID)
		*result.(*tooltypes.ToolAttachment) = tooltypes.ToolAttachment{Type: "image", ArtifactID: "saved-image", MimeType: "image/png"}
		return nil
	}}
	params.Script = true
	result, err := service.executeTool(t.Context(), params)
	require.NoError(t, err)
	var decoded runnerpayload.ToolExecuteResult
	require.NoError(t, json.Unmarshal(mustJSON(t, result), &decoded))
	assert.Equal(t, "transport", decoded.FailureKind, "a hook cannot turn a failure into a success")
	assert.Equal(t, "unknown", decoded.FailureOutcome)
	assert.True(t, decoded.Modified)
	assert.Equal(t, "image/png", decoded.Result.Structured.Attachments[0].MimeType, "the daemon authorizes image references")
	assert.NotContains(t, string(mustJSON(t, result)), "raw secret")
}

func TestScriptCallBashReportsExitCodesAndTimeoutsAsResults(t *testing.T) {
	bash := tools.NewBashTool(false)
	service, run, params := newToolService(t, func(ctx context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		result := bash.Execute(ctx, tools.NewBasicState(ctx, tools.WithWorkingDirectory(t.TempDir())), request.Input)
		return agentenv.ToolExecution{Input: request.Input, Result: result, StructuredResult: result.StructuredData()}, nil
	})
	run.manifest.Tools[0].Name, params.Name = "bash", "bash"
	for command, want := range map[string]string{
		"exit 7":  `{"exitCode":7,"timedOut":false}`,
		"sleep 5": `{"exitCode":null,"timedOut":true}`,
	} {
		params.Input = mustJSON(t, map[string]any{"command": "echo partial; " + command, "description": "fail", "timeout": 1})
		params.Script = true
		result, err := service.executeTool(t.Context(), params)
		require.NoError(t, err)
		assert.True(t, result.Result.Structured.Success)
		assert.Empty(t, result.FailureKind)
		assert.JSONEq(t, want, string(mustJSON(t, result.Result.Structured.Data)))
		assert.Contains(t, string(mustJSON(t, result.Result.Structured.Metadata)), "partial")

		params.Script = false
		result, err = service.executeTool(t.Context(), params)
		require.NoError(t, err)
		assert.False(t, result.Result.Structured.Success, "a direct call still reports a failure")
	}
}

func TestScriptCallAppliesStrictHooks(t *testing.T) {
	service, peer := newSessionTestService(t, llmtypes.Config{AllowedTools: []string{"clock_now"}})
	peer.registration.Subscriptions = []extensions.Subscription{{Event: extensions.EventToolCall}}
	peer.handleEvent = func(json.RawMessage) any { return "not an event result" }
	open := sessionTestOpen("strict")
	_, err := service.openRun(t.Context(), open)
	require.NoError(t, err)
	for _, script := range []bool{false, true} {
		result := callService[runnerpayload.ToolExecuteResult](t, service, protocol.MethodToolExecute, runnerpayload.ToolExecuteParams{
			RunID: open.RunID, ToolCallID: "call", Name: "clock_now", Input: json.RawMessage(`{}`), Script: script,
		})
		assert.Equal(t, script, result.FailureKind == "blocked", "a failed hook blocks only a script's call")
	}
}

func TestRunnerAgentInitTurnPermissions(t *testing.T) {
	names := []string{"clock_now", "clock_sleep"}
	service, peer := newSessionTestService(t, llmtypes.Config{AllowedTools: names})
	peer.registration.Subscriptions = []extensions.Subscription{{Event: extensions.EventAgentInit}}
	disabled := names
	peer.handleEvent = func(json.RawMessage) any {
		return extensions.EventResult{Tools: &extensions.ToolListPatch{Disable: disabled}}
	}
	open := sessionTestOpen("clock-permissions")
	_, err := service.openRun(t.Context(), open)
	require.NoError(t, err)
	run := service.runs[open.RunID]
	initTurn := func() []string {
		t.Helper()
		return callService[runnerpayload.LifecycleDispatchResult](t, service, protocol.MethodLifecycleDispatch, runnerpayload.LifecycleDispatchParams{
			RunID: open.RunID, Event: runnerpayload.LifecycleAgentInit, AllowedTools: names,
		}).AllowedTools
	}
	assert.Empty(t, initTurn())
	local, err := run.environment.ExecuteTool(t.Context(), agentenv.ToolRequest{Name: "clock_now", Input: `{}`}, nil)
	require.NoError(t, err)
	assert.Equal(t, "blocked", local.FailureKind, "local execution also enforces the patch without the RPC gate")
	call := func(script bool) runnerpayload.ToolExecuteResult {
		return callService[runnerpayload.ToolExecuteResult](t, service, protocol.MethodToolExecute, runnerpayload.ToolExecuteParams{
			RunID: open.RunID, ToolCallID: "call", Name: "clock_now", Input: json.RawMessage(`{}`), Script: script,
		})
	}
	for _, script := range []bool{false, true} {
		blocked := call(script)
		assert.Equal(t, "blocked", blocked.FailureKind)
		assert.Equal(t, "not_started", blocked.FailureOutcome)
		assert.Equal(t, tooltypes.OutcomeBlockedByExtension, blocked.Result.Structured.Outcome)
		assert.Equal(t, "blocked", blocked.Metrics.Outcome)
	}
	disabled = nil
	initTurn()
	allowed := call(true)
	assert.True(t, allowed.Result.Structured.Success, allowed.Result.Error)
	var now time.Time
	require.NoError(t, json.Unmarshal(mustJSON(t, allowed.Result.Structured.Data), &now))
	assert.False(t, now.IsZero())
}

func TestRunnerCodeModeNegotiation(t *testing.T) {
	for _, test := range []struct {
		name, mode  string
		unsupported bool
		options     *llmtypes.ExecutionOptions
		want        string
	}{
		{name: "on", mode: "on", want: "on"},
		{name: "only", mode: "only", want: "only"},
		{name: "an older daemon gets the tools directly", mode: "only", unsupported: true},
		{name: "no tools", mode: "only", options: &llmtypes.ExecutionOptions{NoTools: new(true)}},
		{name: "an allowlist without code_execute", mode: "only", options: &llmtypes.ExecutionOptions{AllowedTools: &[]string{"file_read", "grep_tool"}}},
		{name: "the option selects only", mode: "off", options: &llmtypes.ExecutionOptions{CodeMode: new("only")}, want: "only"},
		{name: "the option turns it off", mode: "only", options: &llmtypes.ExecutionOptions{CodeMode: new("off")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := extensions.EmptyRuntime()
			t.Cleanup(func() { require.NoError(t, runtime.Close()) })
			service := newRegisteredTestService(t, t.TempDir(), ServiceOptions{
				RuntimeProvider: staticRuntimeProvider{runtime: runtime},
				ConfigLoader:    func(string) (llmtypes.Config, error) { return llmtypes.Config{CodeMode: test.mode}, nil },
			})
			require.NoError(t, service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-1", Generation: 1, ScriptToolCalls: !test.unsupported}))
			probe, err := service.ProbeManifestForCWDWithOptions(t.Context(), "", "", test.options)
			require.NoError(t, err)
			manifest, err := service.openRun(t.Context(), protocol.RunOpenParams{
				RunID: "run", ConversationID: "conversation", CodeExecution: true, ScriptToolCalls: !test.unsupported, Options: test.options,
			})
			require.NoError(t, err)
			assert.Equal(t, probe.Digest, manifest.Digest, "idle discovery and run.open must negotiate the same fields")
			assert.Equal(t, test.want, manifest.Config.CodeMode)
			assert.Equal(t, test.want != "", manifest.Capabilities.ScriptToolCalls)
			if manifest.Config.Options != nil {
				assert.Nil(t, manifest.Config.Options.CodeMode, "the settled mode replaces the consumed option")
			}
			for _, tool := range manifest.Tools {
				if test.want == "" {
					assert.NotEqual(t, "code_execute", tool.Name)
					assert.Nil(t, tool.OutputSchema, "older daemons rehash the manifest without this field")
				}
			}
		})
	}
}

func TestBuildWireManifestAddsCodeModeNotesOnlyWithCodeMode(t *testing.T) {
	bash := tools.NewBashTool(false)
	local := agentenv.Manifest{WorkingDirectory: t.TempDir(), Tools: []agentenv.ToolDefinition{{
		Name: bash.Name(), Description: bash.Description(), InputSchema: map[string]any{"type": "object"},
		Placement: agentenv.ToolPlacementEnvironment, Tool: bash,
	}}}
	for mode, want := range map[string]bool{"": false, "off": false, "on": true, "only": true} {
		manifest, err := buildWireManifest(local, llmtypes.Config{CodeMode: mode}, nil, "runner-1", "run-1", 1, nil)
		require.NoError(t, err)
		description := manifest.Tools[0].Description
		assert.True(t, strings.HasPrefix(description, bash.Description()), mode)
		assert.Equal(t, want, strings.Contains(description, bash.CodeModeDescription()), mode)
	}
}
