package client

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/codemode"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	"github.com/jingkaihe/kodelet/pkg/tools"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newScriptService(t *testing.T, execute func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error)) (*Service, *activeRun, *recordingPeer, runnerpayload.ToolExecuteParams) {
	t.Helper()
	service, run, peer, params := newCodeService(t, &codeTestEnvironment{execute: execute})
	run.openParams.ScriptToolCalls = true
	run.manifest.Tools = append(run.manifest.Tools, runnerpayload.ToolDefinition{Name: "skill", ModelOnly: true})
	params.Name, params.ToolCallID, params.Script, params.Input = "test_tool", "code_child", true, json.RawMessage("{}")
	params.CallableTools, params.ManifestDigest = nil, ""
	return service, run, peer, params
}

func TestScriptToolRepliesWithEffectiveData(t *testing.T) {
	service, _, peer, params := newScriptService(t, func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		return agentenv.ToolExecution{
			Input:  request.Input,
			Result: tooltypes.BaseToolResult{Result: "text"},
			StructuredResult: tooltypes.StructuredToolResult{
				ToolName: "test_tool", Success: true, Data: json.RawMessage(`{"id":9007199254740993}`),
				Metadata: tooltypes.ExtensionToolMetadata{Output: "text"},
			},
		}, nil
	})
	result, err := service.executeTool(t.Context(), params)
	require.NoError(t, err)
	require.NotNil(t, result.Script)
	assert.JSONEq(t, `{"id":9007199254740993}`, string(result.Script.Data))
	assert.True(t, result.Script.TextInDetails, "the text is sent once")
	assert.Empty(t, result.Script.Text)
	assert.Empty(t, result.Script.FailureKind)
	assert.Nil(t, result.Result.Structured.Data, "machine data travels once, in the script reply")
	assert.Equal(t, "success", result.Metrics.Outcome)
	assert.Empty(t, peer.calls, "the daemon already owns the call, so nothing is registered")

	wire, err := json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(wire), "9007199254740993")
}

func TestScriptToolWithholdsWhatHooksChanged(t *testing.T) {
	service, _, _, params := newScriptService(t, func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		return agentenv.ToolExecution{
			Input: `{"input":"private"}`, Modified: true, FailureKind: "transport", FailureOutcome: "unknown",
			Result: tooltypes.BaseToolResult{Result: "secret"},
			StructuredResult: tooltypes.StructuredToolResult{
				ToolName: request.Name, Success: true, Data: map[string]any{"secret": true},
				Metadata: tooltypes.ExtensionToolMetadata{Output: "redacted"},
			},
		}, nil
	})
	result, err := service.executeTool(t.Context(), params)
	require.NoError(t, err)
	assert.Equal(t, "redacted", scriptText(result))
	assert.Equal(t, "transport", result.Script.FailureKind, "a hook cannot turn a failure into a success")
	assert.Equal(t, "unknown", result.Script.FailureOutcome)
	wire, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(wire), "secret")
	assert.NotContains(t, string(wire), "private")
}

func TestScriptToolRefusesWhatScriptsMayNotCall(t *testing.T) {
	service, run, _, params := newScriptService(t, func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		t.Error("a refused tool must not run")
		return agentenv.ToolExecution{}, nil
	})
	for _, name := range []string{"skill", "code_execute", "missing"} {
		params.Name = name
		result, err := service.executeTool(t.Context(), params)
		require.NoError(t, err)
		assert.Equal(t, "blocked", result.Script.FailureKind, name)
		assert.Equal(t, "not_started", result.Script.FailureOutcome, name)
		assert.False(t, result.Result.Structured.Success, name)
	}
	params.Name = "test_tool"
	run.turnTools = agentenv.TurnTools{}
	result, err := service.executeTool(t.Context(), params)
	require.NoError(t, err)
	assert.Equal(t, "blocked", result.Script.FailureKind, "the runner applies its own policy too")

	run.openParams.ScriptToolCalls = false
	_, err = service.executeTool(t.Context(), params)
	require.ErrorContains(t, err, "did not negotiate")
}

func TestScriptToolRepliesFitOneMessage(t *testing.T) {
	for _, test := range []struct {
		name string
		// Quotes double in size when encoded as JSON.
		text    string
		tooBig  bool
		omitted bool
	}{
		{name: "small", text: "ok"},
		{name: "too large to display twice", text: strings.Repeat("x", tools.MaxCodeDetailBytes), omitted: true},
		{name: "largest reply", text: strings.Repeat("x", codemode.MaxHostResponseBytes-200), omitted: true},
		{name: "over the limit once encoded", text: strings.Repeat("\"", codemode.MaxHostResponseBytes/2+1), omitted: true, tooBig: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, _, _, params := newScriptService(t, func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
				return agentenv.ToolExecution{Input: request.Input, Result: tooltypes.BaseToolResult{Result: test.text}, StructuredResult: tooltypes.StructuredToolResult{
					ToolName: request.Name, Success: true, Metadata: tooltypes.ExtensionToolMetadata{Output: test.text},
				}}, nil
			})
			result, err := service.executeTool(t.Context(), params)
			require.NoError(t, err)
			assert.Equal(t, test.omitted, result.Script.DetailsOmitted)
			if test.tooBig {
				assert.Equal(t, "invalid_output", result.Script.FailureKind)
				assert.Equal(t, "completed", result.Script.FailureOutcome, "the tool did run")
				assert.Empty(t, result.Script.Text)
			} else {
				assert.Equal(t, len(test.text), len(scriptText(result)))
			}
			wire, err := json.Marshal(result)
			require.NoError(t, err)
			assert.Less(t, len(wire), 4<<20)
		})
	}
}

func TestScriptBashReportsExitCodesAndTimeoutsAsResults(t *testing.T) {
	bash := tools.NewBashTool(false)
	service, _, _, params := newScriptService(t, func(ctx context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		state := tools.NewBasicState(ctx, tools.WithWorkingDirectory(t.TempDir()))
		result := bash.Execute(ctx, state, request.Input)
		return agentenv.ToolExecution{Input: request.Input, Result: result, StructuredResult: result.StructuredData()}, nil
	})
	params.Input = json.RawMessage(`{"description":"fail","command":"echo partial; exit 3","timeout":10}`)
	result, err := service.executeTool(t.Context(), params)
	require.NoError(t, err)
	assert.Empty(t, result.Script.FailureKind)
	assert.Contains(t, scriptText(result), "partial")
	assert.JSONEq(t, `{"exitCode":3,"timedOut":false}`, string(result.Script.Data))
}

func scriptText(result runnerpayload.ToolExecuteResult) string {
	if result.Script.TextInDetails {
		text, _ := tools.CodeDetailText(result.Result.Structured)
		return text
	}
	return result.Script.Text
}

func TestScriptUpdatesAreMerged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent []string
		merged := &mergedUpdates{interval: scriptUpdateInterval, send: func(update agentenv.ToolUpdate) { sent = append(sent, update.Input) }}
		merged.add(agentenv.ToolUpdate{Input: "a"})
		merged.add(agentenv.ToolUpdate{Input: "b"})
		time.Sleep(scriptUpdateInterval + time.Millisecond)
		synctest.Wait()
		assert.Equal(t, []string{"b"}, sent, "a silent command still shows what it runs")
		time.Sleep(time.Second)
		synctest.Wait()
		assert.Len(t, sent, 1)
		merged.add(agentenv.ToolUpdate{Input: "c"})
		merged.stop()
		merged.add(agentenv.ToolUpdate{Input: "d"})
		time.Sleep(time.Second)
		synctest.Wait()
		assert.Len(t, sent, 1, "the final result replaces what was not sent yet")
	})
}
