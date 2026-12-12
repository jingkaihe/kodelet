package client

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunnerClockToolsScopedToGrantAndPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		grant   bool
		host    []string
		options *llmtypes.ExecutionOptions
		want    []string
	}{
		{"ungranted even if listed", false, []string{"clock_now", "clock_sleep"}, nil, nil},
		{"both granted", true, []string{"clock_now", "clock_sleep"}, nil, []string{"clock_now", "clock_sleep"}},
		{"runner ceiling", true, []string{"clock_now"}, &llmtypes.ExecutionOptions{AllowedTools: new([]string{"clock_now", "clock_sleep"})}, []string{"clock_now"}},
		{"request restriction", true, nil, &llmtypes.ExecutionOptions{AllowedTools: new([]string{"clock_sleep"})}, []string{"clock_sleep"}},
		{"deny all", true, nil, &llmtypes.ExecutionOptions{AllowedTools: new([]string{})}, nil},
		{"disabled", true, nil, &llmtypes.ExecutionOptions{NoTools: new(true)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, _ := newSessionTestService(t, llmtypes.Config{
				AllowedTools: tc.host, ExtensionSettings: map[string]any{"enabled": false},
			})
			manifest := callService[runnerpayload.Manifest](t, service, protocol.MethodRunOpen, protocol.RunOpenParams{
				RunID: "run", ConversationID: "saved", ClockTools: tc.grant, Options: tc.options,
			})
			assert.ElementsMatch(t, tc.want, manifestToolNames(manifest))
			result, err := service.executeTool(t.Context(), runnerpayload.ToolExecuteParams{
				RunID: "run", ToolCallID: "call", Name: "clock_now", Input: json.RawMessage(`{}`),
			})
			require.NoError(t, err)
			if slices.Contains(tc.want, "clock_now") {
				require.True(t, result.Result.Structured.Success)
				_, err := time.Parse(time.RFC3339, result.Result.DisplayOutput)
				require.NoError(t, err)
				assert.Contains(t, result.Result.AssistantFacing, result.Result.DisplayOutput)
			} else {
				assert.Equal(t, "blocked", result.FailureKind)
			}
		})
	}
}

func TestRunnerClockToolsInCodeMode(t *testing.T) {
	service, _ := newSessionTestService(t, llmtypes.Config{
		CodeMode: "only", ExtensionSettings: map[string]any{"enabled": false},
	})
	require.NoError(t, service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-1", Generation: 1, CodeExecution: true}))
	manifest, err := service.openRun(t.Context(), protocol.RunOpenParams{
		RunID: "run", ConversationID: "saved", CodeExecution: true, ClockTools: true,
	})
	require.NoError(t, err)
	assert.Contains(t, manifestToolNames(manifest), "clock_now")
	assert.Contains(t, manifestToolNames(manifest), "clock_sleep")
	assert.Empty(t, service.lastManifestDigest, "a clock grant must not affect discovery for other runs")
	params := runnerpayload.ToolExecuteParams{
		RunID: "run", ToolCallID: "parent", Name: "code_execute",
		ManifestDigest: manifest.Digest, CallableTools: new([]string{"clock_now", "clock_sleep"}),
		Input: mustJSON(t, map[string]string{"code": `
const now = await tools.clock_now({});
if (now.data !== now.text) throw new Error("clock data not available");
try {
  await tools.clock_sleep({seconds: 1});
  throw new Error("clock_sleep ran inside a script");
} catch (e) {
  if (e.kind !== "blocked") throw e;
}
return now.data;`}),
	}
	_, err = service.executeTool(t.Context(), params)
	require.ErrorContains(t, err, "callable set exceeds the pinned manifest")

	params.CallableTools = new([]string{"clock_now"})
	result, err := service.executeTool(t.Context(), params)
	require.NoError(t, err)
	require.True(t, result.Result.Structured.Success, result.Result.Error)
	var meta tooltypes.CodeExecutionMetadata
	require.True(t, tooltypes.ExtractMetadata(result.Result.Structured.Metadata, &meta))
	require.Len(t, meta.Calls, 2)
	assert.Equal(t, "clock_now", meta.Calls[0].ToolName)
	assert.Equal(t, "clock_sleep", meta.Calls[1].ToolName)
	assert.Equal(t, tooltypes.OutcomeBlocked, meta.Calls[1].Outcome())
	require.Len(t, meta.Items, 1)
	var now time.Time
	require.NoError(t, json.Unmarshal(meta.Items[0].Value, &now))
	assert.False(t, now.IsZero())

	require.NoError(t, service.closeRun(t.Context(), "run"))
	manifest, err = service.openRun(t.Context(), protocol.RunOpenParams{
		RunID: "next", ConversationID: "saved", CodeExecution: true,
	})
	require.NoError(t, err)
	assert.NotContains(t, manifestToolNames(manifest), "clock_now")
	assert.NotContains(t, manifestToolNames(manifest), "clock_sleep")
	params.RunID, params.ManifestDigest = "next", manifest.Digest
	_, err = service.executeTool(t.Context(), params)
	assert.ErrorContains(t, err, "callable set exceeds the pinned manifest")
}
