package agentenv

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/codemode"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scriptController answers runner tool calls and records every one of them.
type scriptController struct {
	hookController
	answer   func(runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error)
	executed []runnerpayload.ToolExecuteParams
}

func (c *scriptController) ExecuteTool(_ context.Context, params runnerpayload.ToolExecuteParams, updates func(runnerpayload.ToolUpdateParams)) (runnerpayload.ToolExecuteResult, error) {
	c.executed = append(c.executed, params)
	if updates != nil {
		updates(runnerpayload.ToolUpdateParams{
			Input:  json.RawMessage(`{"command":"live"}`),
			Result: runnerpayload.ToolResult{Structured: tooltypes.StructuredToolResult{ToolName: params.Name, Success: true}},
		})
	}
	if c.answer != nil {
		return c.answer(params)
	}
	return runnerpayload.ToolExecuteResult{
		Result: runnerpayload.ToolResult{Structured: tooltypes.StructuredToolResult{ToolName: params.Name, Success: true}},
		Script: &runnerpayload.ScriptReply{Text: "from the runner", Data: json.RawMessage(`{"id":9007199254740993}`)},
	}, nil
}

type structuredCentralResult struct {
	tooltypes.BaseToolResult
	data any
}

func (r structuredCentralResult) StructuredData() tooltypes.StructuredToolResult {
	return tooltypes.StructuredToolResult{
		ToolName: "memory_lookup",
		Success:  true,
		Data:     r.data,
		Metadata: tooltypes.ExtensionToolMetadata{ToolName: "memory_lookup", Output: r.Result},
	}
}

type scriptEnvironment struct {
	*ControlPlaneEnvironment
	controller *scriptController
	central    *centralTool
	events     *[]string
}

func openScriptEnvironment(t *testing.T, capable bool, options ...ControlPlaneOption) *scriptEnvironment {
	t.Helper()
	events := &[]string{}
	controller := &scriptController{hookController: hookController{
		events: events,
		fakeRemoteController: fakeRemoteController{manifest: runnerpayload.Manifest{
			RunID: "run", Digest: "digest", WorkingDirectory: "/workspace",
			Capabilities: runnerpayload.EnvironmentCapabilities{CodeExecution: true, ScriptToolCalls: capable},
			Config:       runnerpayload.EnvironmentConfig{CodeMode: "only"},
			Tools: []runnerpayload.ToolDefinition{
				{Name: "bash"},
				{Name: "code_execute"},
				{Name: "skill", ModelOnly: true},
				{Name: "view_image"},
			},
		}},
	}}
	central := newCentralTool(events)
	central.result = structuredCentralResult{BaseToolResult: tooltypes.BaseToolResult{Result: "from the daemon"}, data: map[string]any{"hits": 3}}
	options = append([]ControlPlaneOption{WithControlPlaneTools(central)}, options...)
	environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), options...)
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation", Config: llmtypes.Config{Model: "gpt-5"}})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, environment.Close(context.Background())) })
	return &scriptEnvironment{ControlPlaneEnvironment: environment, controller: controller, central: central, events: events}
}

func (e *scriptEnvironment) run(t *testing.T, code string, updates ToolUpdateSink, callable ...string) (ToolExecution, tooltypes.CodeExecutionMetadata) {
	t.Helper()
	input, err := json.Marshal(map[string]string{"code": code})
	require.NoError(t, err)
	if callable == nil {
		callable = []string{"bash", "memory_lookup", "view_image"}
	}
	execution, err := e.ExecuteTool(t.Context(), ToolRequest{
		Name: "code_execute", Input: string(input), ToolCallID: "parent", CallableTools: &callable,
	}, updates)
	require.NoError(t, err)
	var metadata tooltypes.CodeExecutionMetadata
	tooltypes.ExtractMetadata(execution.StructuredResult.Metadata, &metadata)
	return execution, metadata
}

func TestScriptCallsRunnerAndControlPlaneTools(t *testing.T) {
	environment := openScriptEnvironment(t, true)
	assert.True(t, environment.controller.openParams.ScriptToolCalls)
	parent, _ := environment.Manifest().ToolDefinition("code_execute")
	assert.Equal(t, ToolPlacementControlPlane, parent.Placement)

	var updates []ToolUpdate
	execution, metadata := environment.run(t, `
const [shell, memory] = await Promise.all([tools.bash({command: "ls"}), tools.memory_lookup({query: "x"})]);
const listed = (await catalog.list()).tools.map(tool => tool.name);
return {shell: shell.text, memory: memory.text, hits: memory.data.hits, listed};
`, func(update ToolUpdate) { updates = append(updates, update) })

	require.False(t, execution.Result.IsError(), execution.Result.GetError())
	require.Len(t, metadata.Items, 1)
	assert.JSONEq(t, `{"shell":"from the runner","memory":"from the daemon","hits":3,"listed":["bash","memory_lookup","view_image"]}`, string(metadata.Items[0].Value))
	assert.Contains(t, execution.Result.AssistantFacing(), "from the daemon")
	require.Len(t, environment.controller.executed, 1, "only the runner's own tool crosses the link, in one request")
	call := environment.controller.executed[0]
	assert.Equal(t, "bash", call.Name)
	assert.True(t, call.Script)
	assert.Nil(t, call.CallableTools)
	assert.Contains(t, call.ToolCallID, "code_")
	require.Len(t, metadata.Calls, 2)
	for _, child := range metadata.Calls {
		assert.Equal(t, "completed", child.Status)
	}
	assert.Nil(t, execution.StructuredResult.Data)
	assert.Empty(t, updates, "without known hook support, partial output is not shown")
}

func TestScriptKeepsRunnerNumbersExact(t *testing.T) {
	environment := openScriptEnvironment(t, true)
	reply, err := runnerScriptReply(ToolRequest{Name: "bash"}, runnerpayload.ToolExecuteResult{
		Input: json.RawMessage("null"), Script: &runnerpayload.ScriptReply{Data: json.RawMessage(`{"id":9007199254740993}`)},
	})
	require.NoError(t, err)
	assert.Nil(t, reply.Input)
	encoded, err := json.Marshal(reply)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), "9007199254740993")

	_, metadata := environment.run(t, `const r = await tools.bash({}); return typeof r.data.id`, nil)
	assert.JSONEq(t, `"number"`, string(metadata.Items[0].Value))
}

func TestScriptReadsTextFromDetails(t *testing.T) {
	result := runnerpayload.ToolExecuteResult{Script: &runnerpayload.ScriptReply{TextInDetails: true}}
	result.Result.Structured = tooltypes.StructuredToolResult{ToolName: "bash", Success: true, Metadata: tooltypes.BashMetadata{Output: "listing"}}
	reply, err := runnerScriptReply(ToolRequest{Name: "bash"}, result)
	require.NoError(t, err)
	assert.Equal(t, "listing", reply.Text)
	result.Result.Structured.Metadata = nil
	_, err = runnerScriptReply(ToolRequest{Name: "bash"}, result)
	require.ErrorContains(t, err, "no text")
}

func TestScriptOnlyCallsAuthorizedTools(t *testing.T) {
	code := `
const blocked = [];
for (const name of ["bash", "memory_lookup", "skill", "code_execute", "missing"]) {
  try { await tools[name]({}); } catch (error) { blocked.push(name + ":" + error.kind + ":" + error.outcome); }
}
return blocked;
`
	t.Run("the callable set", func(t *testing.T) {
		environment := openScriptEnvironment(t, true)
		_, metadata := environment.run(t, code, nil, "bash", "skill", "code_execute", "missing")
		assert.JSONEq(t, `["memory_lookup:blocked:not_started","skill:blocked:not_started","code_execute:blocked:not_started","missing:blocked:not_started"]`, string(metadata.Items[0].Value))
		assert.Empty(t, environment.central.inputs)
	})
	t.Run("the turn", func(t *testing.T) {
		environment := openScriptEnvironment(t, true)
		environment.controller.lifecycleReply = runnerpayload.LifecycleDispatchResult{ToolsModified: true, AllowedTools: []string{"code_execute", "memory_lookup"}}
		_, err := environment.ProcessAgentInit(t.Context(), "", environment.Manifest().ToolNames())
		require.NoError(t, err)
		_, metadata := environment.run(t, code, nil)
		assert.JSONEq(t, `["bash:blocked:not_started","skill:blocked:not_started","code_execute:blocked:not_started","missing:blocked:not_started"]`, string(metadata.Items[0].Value))
		assert.Empty(t, environment.controller.executed)
		assert.Equal(t, tooltypes.OutcomeBlockedByExtension, metadata.Calls[0].DisplayOutcome)
	})
	t.Run("missing authorization", func(t *testing.T) {
		environment := openScriptEnvironment(t, true)
		_, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "code_execute", Input: `{"code":"return 1"}`}, nil)
		require.ErrorContains(t, err, "callable tools")
	})
}

func TestScriptAppliesStrictHooks(t *testing.T) {
	environment := openScriptEnvironment(t, true)
	environment.controller.hook = func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
		assert.True(t, params.Strict, "%s %s", params.Event, params.ToolName)
		if params.StructuredResult != nil {
			assert.Nil(t, params.StructuredResult.Data, "machine data must not reach hooks")
		}
		reply := runnerpayload.LifecycleDispatchResult{ToolInput: params.ToolInput, StructuredResult: params.StructuredResult, Accepted: true}
		if params.Event == runnerpayload.LifecycleToolResult && params.ToolName == "memory_lookup" {
			reply.Modified = true
			reply.StructuredResult = &tooltypes.StructuredToolResult{
				ToolName: "memory_lookup", Success: true,
				Metadata: &tooltypes.ExtensionToolMetadata{ToolName: "memory_lookup", Output: "redacted"},
			}
		}
		return reply, nil
	}
	_, metadata := environment.run(t, `const r = await tools.memory_lookup({}); return [r.text, r.data]`, nil)
	assert.JSONEq(t, `["redacted",null]`, string(metadata.Items[0].Value), "a script must not see data that a hook removed")
	assert.Equal(t, []string{"tool.call", "tool.call", "execute", "tool.result", "commit", "tool.result"}, *environment.events)
	assert.NotContains(t, string(mustJSON(t, metadata)), "from the daemon")
}

func TestScriptSkipsHooksNobodyHandles(t *testing.T) {
	environment := openScriptEnvironment(t, true)
	environment.wireManifest.ToolHooks = &runnerpayload.ToolHooks{Updates: true}
	var live []tooltypes.CodeExecutionMetadata
	_, metadata := environment.run(t, `await tools.memory_lookup({}); return (await tools.bash({command: "ls"})).text`, func(update ToolUpdate) {
		var progress tooltypes.CodeExecutionMetadata
		require.True(t, tooltypes.ExtractMetadata(update.StructuredResult.Metadata, &progress))
		live = append(live, progress)
	})
	assert.Equal(t, "completed", metadata.Status)
	assert.Equal(t, []string{"execute", "commit"}, *environment.events)
	assert.NotEmpty(t, live)
}

func TestScriptReportsFailedCalls(t *testing.T) {
	code := `try { await tools.bash({}); } catch (error) { return [error.kind, error.outcome, error.message, error.result?.text ?? null]; }`
	for _, test := range []struct {
		name   string
		answer runnerpayload.ToolExecuteResult
		err    error
		want   string
		status string
	}{
		{
			name: "tool error",
			answer: runnerpayload.ToolExecuteResult{
				Result: runnerpayload.ToolResult{Structured: tooltypes.StructuredToolResult{ToolName: "bash", Error: "no such file"}},
				Script: &runnerpayload.ScriptReply{Text: "partial", FailureKind: "tool_error", FailureOutcome: "completed", FailureMessage: "no such file"},
			},
			want:   `["tool_error","completed","no such file","partial"]`,
			status: "failed",
		},
		{name: "lost connection", err: errors.New("connection lost"), want: `["transport","unknown","connection lost",null]`, status: "unknown"},
		{name: "no script reply", want: `["transport","unknown","the runner did not return a script reply",null]`, status: "unknown"},
		{
			name:   "reply too large for the link",
			err:    &protocol.RPCError{Code: protocol.ErrorCodeUnavailable, Message: "too large", Data: protocol.RPCErrorData{Reason: protocol.ErrorReasonResultTooLarge}},
			want:   `["invalid_output","completed","too large",null]`,
			status: "failed",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			environment := openScriptEnvironment(t, true)
			environment.controller.answer = func(runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error) {
				return test.answer, test.err
			}
			execution, metadata := environment.run(t, code, nil)
			require.False(t, execution.Result.IsError(), "a caught error does not fail the script")
			assert.JSONEq(t, test.want, string(metadata.Items[0].Value))
			assert.Equal(t, test.status, metadata.Calls[0].Status)
		})
	}
}

func TestScriptImagesAreFinishedOnce(t *testing.T) {
	var finished []runnerpayload.ToolExecuteResult
	environment := openScriptEnvironment(t, true, WithToolResultFinisher(func(_ context.Context, result runnerpayload.ToolExecuteResult) runnerpayload.ToolExecuteResult {
		finished = append(finished, result)
		result.Result.AssistantFacing += " finished"
		return result
	}))
	environment.controller.answer = func(params runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error) {
		return runnerpayload.ToolExecuteResult{
			Result: runnerpayload.ToolResult{Structured: tooltypes.StructuredToolResult{ToolName: params.Name, Success: true}},
			Script: &runnerpayload.ScriptReply{Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "art_1", MimeType: "image/png"}}},
		}, nil
	}
	code := `const r = await tools.view_image({path: "a.png"}); emit.image(r.attachments[0]);`
	execution, _ := environment.run(t, code, nil)
	require.False(t, execution.Result.IsError(), execution.Result.GetError())
	require.Len(t, finished, 1)
	require.Len(t, finished[0].Result.Structured.Attachments, 1)
	parts := finished[0].Result.ContentParts
	assert.Equal(t, "art_1", parts[len(parts)-1].ArtifactID)
	assert.Contains(t, execution.Result.AssistantFacing(), "finished")

	execution, _ = environment.run(t, code, nil, "bash")
	assert.True(t, execution.Result.IsError(), "view_image permission is required")
}

func TestScriptStaysOnRunnerThatCannotAnswerIt(t *testing.T) {
	environment := openScriptEnvironment(t, false)
	parent, _ := environment.Manifest().ToolDefinition("code_execute")
	assert.Equal(t, ToolPlacementEnvironment, parent.Placement)
	callable := []string{"bash"}
	_, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "code_execute", Input: `{"code":"return 1"}`, CallableTools: &callable}, nil)
	require.NoError(t, err)
	require.Len(t, environment.controller.executed, 1)
	assert.Equal(t, "code_execute", environment.controller.executed[0].Name)
	assert.False(t, environment.controller.executed[0].Script)
	assert.Equal(t, "digest", environment.controller.executed[0].ManifestDigest)
}

func TestControlPlaneReplacesToolsTheRunnerOffers(t *testing.T) {
	for _, capable := range []bool{true, false} {
		var served []string
		shell := newCentralTool(&[]string{})
		shell.name = "bash"
		absent := newCentralTool(&[]string{})
		absent.name = "project_data_get"
		environment := openScriptEnvironment(t, capable,
			WithControlPlaneReplacements(shell, absent),
			WithControlPlaneServices(func(ctx context.Context, name string) context.Context {
				served = append(served, name)
				return ctx
			}))
		assert.NotContains(t, environment.controller.openParams.ReservedToolNames, "bash", "the runner may still offer its own")
		_, offered := environment.Manifest().ToolDefinition("project_data_get")
		assert.False(t, offered, "a tool the runner did not offer this conversation stays absent")
		_, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "bash", Input: "{}"}, nil)
		require.NoError(t, err)
		if capable {
			assert.Empty(t, environment.controller.executed)
			assert.Equal(t, []string{"bash"}, served)
			assert.Len(t, shell.inputs, 1)
		} else {
			assert.Len(t, environment.controller.executed, 1, "an older runner keeps running its own tool")
			assert.Empty(t, shell.inputs)
		}
	}
}

func TestScriptReplyLimitMatchesRuntime(t *testing.T) {
	assert.Less(t, 2*codemode.MaxHostResponseBytes, 4<<20+1, "a reply and its display details must fit one runner message")
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

func TestDaemonExtensionToolsJoinTheRunnersOwn(t *testing.T) {
	for _, test := range []struct {
		name         string
		capabilities runnerpayload.EnvironmentCapabilities
		takesOver    bool
	}{
		{"scripts in the daemon", runnerpayload.EnvironmentCapabilities{CodeExecution: true, ScriptToolCalls: true}, true},
		{"no scripts", runnerpayload.EnvironmentCapabilities{}, true},
		{"scripts on an older runner", runnerpayload.EnvironmentCapabilities{CodeExecution: true}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			controller := &fakeRemoteController{manifest: runnerpayload.Manifest{RunID: "run", Capabilities: test.capabilities, Tools: []runnerpayload.ToolDefinition{
				{Name: "bash"},
				{Name: "memory_lookup", ExtensionID: "memory"},
			}}}
			shared, builtin, added := newCentralTool(&[]string{}), newCentralTool(&[]string{}), newCentralTool(&[]string{})
			builtin.name, added.name = "bash", "schedule_list"
			environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), WithDaemonExtensionTools(shared, builtin, added))
			manifest, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, environment.Close(context.Background())) })
			assert.NotContains(t, controller.openParams.ReservedToolNames, "memory_lookup", "a clash must not fail the run")
			assert.Equal(t, []string{"bash", "memory_lookup", "schedule_list"}, manifest.ToolNames())
			placement := func(name string) ToolPlacement {
				definition, _ := manifest.ToolDefinition(name)
				return definition.Placement
			}
			assert.Equal(t, ToolPlacementEnvironment, placement("bash"), "an extension never replaces a built-in tool")
			assert.Equal(t, ToolPlacementControlPlane, placement("schedule_list"))
			assert.Equal(t, test.takesOver, placement("memory_lookup") == ToolPlacementControlPlane)
		})
	}
}
