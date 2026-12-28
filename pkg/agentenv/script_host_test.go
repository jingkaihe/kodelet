package agentenv

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func openScriptHost(t *testing.T, manifest runnerpayload.Manifest, options ControlPlaneOptions) *centralFixture {
	t.Helper()
	fixture := openCentral(t, manifest, llmtypes.Config{Model: "gpt-5"}, options)
	fixture.tool.result = structuredCentralResult{BaseToolResult: tooltypes.BaseToolResult{Result: "from the daemon"}, data: map[string]any{"hits": 3}}
	return fixture
}

func (f *centralFixture) run(t *testing.T, code string, updates ToolUpdateSink, callable ...string) (ToolExecution, tooltypes.CodeExecutionMetadata) {
	t.Helper()
	if callable == nil {
		callable = []string{"bash", "memory_lookup", "view_image"}
	}
	execution, err := f.ExecuteTool(t.Context(), ToolRequest{
		Name: "code_execute", Input: string(mustJSON(t, map[string]string{"code": code})), ToolCallID: "parent", CallableTools: &callable,
	}, updates)
	require.NoError(t, err)
	var metadata tooltypes.CodeExecutionMetadata
	tooltypes.ExtractMetadata(execution.StructuredResult.Metadata, &metadata)
	return execution, metadata
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

func TestScriptCallsRunnerAndControlPlaneTools(t *testing.T) {
	fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{})
	assert.True(t, fixture.controller.openParams.ScriptToolCalls)
	updated := false
	execution, metadata := fixture.run(t, `
const [shell, memory] = await Promise.all([tools.bash({command: "ls"}), tools.memory_lookup({query: "x"})]);
const listed = (await catalog.list()).tools.map(tool => tool.name);
return {shell: shell.text, id: typeof shell.data.id, memory: memory.text, hits: memory.data.hits, listed};
`, func(ToolUpdate) { updated = true })
	require.False(t, execution.Result.IsError(), execution.Result.GetError())
	require.Len(t, metadata.Items, 1)
	assert.JSONEq(t, `{"shell":"from the runner","id":"number","memory":"from the daemon","hits":3,"listed":["bash","memory_lookup","view_image"]}`, string(metadata.Items[0].Value))
	assert.Contains(t, execution.Result.AssistantFacing(), "from the daemon")
	require.Len(t, fixture.controller.executed, 1, "only the runner's own tool crosses the link, in one request")
	call := fixture.controller.executed[0]
	assert.Equal(t, "bash", call.Name)
	assert.True(t, call.Script)
	assert.Contains(t, call.ToolCallID, "code_")
	require.Len(t, metadata.Calls, 2)
	for _, child := range metadata.Calls {
		assert.Equal(t, "completed", child.Status)
	}
	assert.False(t, updated, "without known hook support, partial output is not shown")
}

func TestScriptOnlyCallsAuthorizedTools(t *testing.T) {
	code := `
const blocked = [];
for (const name of ["bash", "memory_lookup", "skill", "code_execute", "missing"]) {
  try { await tools[name]({}); } catch (error) { blocked.push([name, error.kind, error.outcome].join(":")); }
}
return blocked;
`
	t.Run("the callable set", func(t *testing.T) {
		fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{})
		_, metadata := fixture.run(t, code, nil, "bash", "skill", "code_execute", "missing")
		assert.JSONEq(t, `["memory_lookup:blocked:not_started","skill:blocked:not_started","code_execute:blocked:not_started","missing:blocked:not_started"]`, string(metadata.Items[0].Value))
		assert.Empty(t, fixture.tool.inputs)
		execution, _ := fixture.run(t, `emit.image("art_1")`, nil, "bash")
		assert.True(t, execution.Result.IsError(), "images need view_image permission")
	})
	t.Run("the turn", func(t *testing.T) {
		fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{})
		fixture.controller.lifecycleReply = runnerpayload.LifecycleDispatchResult{ToolsModified: true, AllowedTools: []string{"code_execute", "memory_lookup"}}
		_, err := fixture.ProcessAgentInit(t.Context(), "", fixture.Manifest().ToolNames())
		require.NoError(t, err)
		_, metadata := fixture.run(t, code, nil)
		assert.JSONEq(t, `["bash:blocked:not_started","skill:blocked:not_started","code_execute:blocked:not_started","missing:blocked:not_started"]`, string(metadata.Items[0].Value))
		assert.Empty(t, fixture.controller.executed)
		assert.Equal(t, tooltypes.OutcomeBlockedByExtension, metadata.Calls[0].DisplayOutcome)
	})
	t.Run("missing authorization", func(t *testing.T) {
		fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{})
		_, err := fixture.ExecuteTool(t.Context(), ToolRequest{Name: "code_execute", Input: `{"code":"return 1"}`}, nil)
		require.ErrorContains(t, err, "callable tools")
	})
}

func TestScriptAppliesStrictHooks(t *testing.T) {
	fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{})
	fixture.controller.hook = func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
		assert.True(t, params.Strict, "%s %s", params.Event, params.ToolName)
		reply := runnerpayload.LifecycleDispatchResult{ToolInput: params.ToolInput, StructuredResult: params.StructuredResult, Accepted: true}
		if params.Event == runnerpayload.LifecycleToolResult {
			assert.Nil(t, params.StructuredResult.Data, "machine data must not reach hooks")
			if params.ToolName == "memory_lookup" {
				reply.Modified = true
				reply.StructuredResult = &tooltypes.StructuredToolResult{
					ToolName: "memory_lookup", Success: true,
					Metadata: &tooltypes.ExtensionToolMetadata{ToolName: "memory_lookup", Output: "redacted"},
				}
			}
		}
		return reply, nil
	}
	_, metadata := fixture.run(t, `const r = await tools.memory_lookup({}); return [r.text, r.data]`, nil)
	assert.JSONEq(t, `["redacted",null]`, string(metadata.Items[0].Value), "a script must not see data that a hook removed")
	assert.Equal(t, []string{"tool.call", "tool.call", "execute", "tool.result", "tool.result"}, *fixture.events)
	assert.NotContains(t, string(mustJSON(t, metadata)), "from the daemon")
}

func TestScriptKeepsToolCardsForDisplayOnly(t *testing.T) {
	fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{})
	fixture.controller.answer = func(params runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error) {
		return runnerpayload.ToolExecuteResult{Result: runnerpayload.ToolResult{Structured: tooltypes.StructuredToolResult{
			ToolName: params.Name, Success: true, Metadata: tooltypes.ExtensionToolMetadata{Output: "chart", CardHTML: "<b>ui-only</b>"},
		}}}, nil
	}
	execution, metadata := fixture.run(t, `return await tools.bash({command: "ls"})`, nil)
	require.Len(t, metadata.Calls, 1)
	assert.Equal(t, "<b>ui-only</b>", metadata.Calls[0].Result.Metadata.(tooltypes.ExtensionToolMetadata).CardHTML)
	assert.Contains(t, execution.Result.AssistantFacing(), "chart")
	assert.NotContains(t, execution.Result.AssistantFacing(), "ui-only")
}

func TestScriptSkipsHooksNobodyHandles(t *testing.T) {
	manifest := centralManifest()
	manifest.ToolHooks = &runnerpayload.ToolHooks{Updates: true}
	fixture := openScriptHost(t, manifest, ControlPlaneOptions{})
	updated := false
	_, metadata := fixture.run(t, `await tools.memory_lookup({}); return (await tools.bash({command: "ls"})).text`, func(ToolUpdate) { updated = true })
	assert.Equal(t, "completed", metadata.Status)
	assert.Equal(t, []string{"execute"}, *fixture.events)
	assert.True(t, updated)
}

func TestScriptReportsFailedCalls(t *testing.T) {
	code := `try { await tools.bash({}); } catch (error) { return [error.kind, error.outcome, error.message, error.result?.text ?? null]; }`
	failed := runnerpayload.ToolResult{
		DisplayOutput: "partial",
		Structured:    tooltypes.StructuredToolResult{ToolName: "bash", Error: "no such file"},
	}
	redacted := runnerpayload.ToolResult{Structured: tooltypes.StructuredToolResult{
		ToolName: "bash", Success: true, Metadata: tooltypes.ExtensionToolMetadata{Output: "redacted"},
	}}
	for _, test := range []struct {
		name   string
		answer runnerpayload.ToolExecuteResult
		err    error
		want   string
		status string
	}{
		{name: "tool error", answer: runnerpayload.ToolExecuteResult{Result: failed}, want: `["tool_error","completed","no such file","partial"]`, status: "failed"},
		{
			name:   "a hook cannot turn a failure into a success",
			answer: runnerpayload.ToolExecuteResult{Result: redacted, Modified: true, FailureKind: "transport", FailureOutcome: "unknown"},
			want:   `["transport","unknown","","redacted"]`, status: "unknown",
		},
		{name: "lost connection", err: errors.New("connection lost"), want: `["transport","unknown","connection lost",null]`, status: "unknown"},
		{
			name: "reply too large for the link",
			err:  &protocol.RPCError{Code: protocol.ErrorCodeUnavailable, Message: "too large", Data: protocol.RPCErrorData{Reason: protocol.ErrorReasonResultTooLarge}},
			want: `["invalid_output","completed","too large",""]`, status: "failed",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{})
			fixture.controller.answer = func(runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error) {
				return test.answer, test.err
			}
			execution, metadata := fixture.run(t, code, nil)
			require.False(t, execution.Result.IsError(), "a caught error does not fail the script")
			assert.JSONEq(t, test.want, string(metadata.Items[0].Value))
			assert.Equal(t, test.status, metadata.Calls[0].Status)
		})
	}
}

func TestScriptImagesAreFinishedOnce(t *testing.T) {
	var finished []runnerpayload.ToolExecuteResult
	fixture := openScriptHost(t, centralManifest(), ControlPlaneOptions{FinishResult: func(_ context.Context, result runnerpayload.ToolExecuteResult) runnerpayload.ToolExecuteResult {
		finished = append(finished, result)
		result.Result.AssistantFacing += " finished"
		return result
	}})
	fixture.controller.answer = func(params runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error) {
		return runnerpayload.ToolExecuteResult{Result: runnerpayload.ToolResult{Structured: tooltypes.StructuredToolResult{
			ToolName: params.Name, Success: true, Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "art_1", MimeType: "image/png"}},
		}}}, nil
	}
	execution, _ := fixture.run(t, `const r = await tools.view_image({path: "a.png"}); emit.image(r.attachments[0]);`, nil)
	require.False(t, execution.Result.IsError(), execution.Result.GetError())
	require.Len(t, finished, 1)
	require.Len(t, finished[0].Result.Structured.Attachments, 1)
	parts := finished[0].Result.ContentParts
	assert.Equal(t, "art_1", parts[len(parts)-1].ArtifactID)
	assert.Contains(t, execution.Result.AssistantFacing(), "finished")
}

func TestScriptReply(t *testing.T) {
	data := map[string]any{"lines": []string{"private original"}}
	for _, test := range []struct {
		name      string
		metadata  tooltypes.ToolMetadata
		data      any
		modified  bool
		text      string
		truncated bool
	}{
		{name: "bash", metadata: &tooltypes.BashMetadata{Output: "shell", Truncation: &tooltypes.BashOutputTruncation{Truncated: true}}, text: "shell", truncated: true},
		{name: "extension", metadata: tooltypes.ExtensionToolMetadata{Output: "extension", Truncated: true}, text: "extension", truncated: true},
		{name: "web", metadata: tooltypes.WebFetchMetadata{Content: "web"}, text: "web"},
		{name: "file as data", metadata: tooltypes.FileReadMetadata{Lines: []string{"private original"}, Truncated: true}, data: data, truncated: true},
		{name: "file changed by a hook", metadata: tooltypes.FileReadMetadata{Lines: []string{"redacted", "last"}}, data: data, modified: true, text: "redacted\nlast"},
		{name: "no details", text: "display"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reply := scriptReply(ToolExecution{
				Input: `{"path":"x"}`, Modified: test.modified, Result: tooltypes.BaseToolResult{Result: "display"},
				StructuredResult: tooltypes.StructuredToolResult{
					Success: true, Metadata: test.metadata, Data: test.data, Attachments: []tooltypes.ToolAttachment{{Type: "image", Path: "/runner/local"}},
				},
			})
			assert.Equal(t, test.text, reply.Text)
			assert.Equal(t, test.truncated, reply.Truncated)
			assert.Equal(t, []tooltypes.ToolAttachment{{Type: "image"}}, reply.Attachments)
			if test.modified {
				assert.Nil(t, reply.Data)
				assert.Nil(t, reply.Input, "a hook's redaction must not be bypassed through arguments")
			} else {
				assert.Equal(t, test.data, reply.Data)
			}
		})
	}
	assert.NotNil(t, scriptReply(ToolExecution{}).Attachments, "scripts can always index attachments")
}
