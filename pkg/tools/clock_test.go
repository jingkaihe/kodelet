package tools

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClockToolInputs(t *testing.T) {
	require.NoError(t, ValidateTools([]string{ClockNowToolName, ClockSleepToolName}))
	now, sleep := toolRegistry[ClockNowToolName], toolRegistry[ClockSleepToolName]
	for _, tool := range []tooltypes.Tool{now, sleep} {
		schema := tooltypes.JSONSchemaForTool(tool)
		assert.Equal(t, "object", schema["type"])
		assert.Equal(t, false, schema["additionalProperties"])
		assert.Equal(t, "string", tooltypes.OutputSchemaForTool(tool)["type"])
		for _, bad := range []string{"", "{", "[]", "null", "1", `{"extra":true}`} {
			assert.Error(t, tool.ValidateInput(nil, bad), bad)
		}
	}
	schema := tooltypes.JSONSchemaForTool(sleep)
	assert.Equal(t, []any{"seconds"}, schema["required"])
	seconds := schema["properties"].(map[string]any)["seconds"].(map[string]any)
	assert.Equal(t, "integer", seconds["type"])
	assert.Equal(t, float64(1), seconds["minimum"])
	assert.Equal(t, float64(maxClockSleepSeconds), seconds["maximum"])
	require.NoError(t, now.ValidateInput(nil, `{}`))
	assert.Error(t, now.ValidateInput(nil, `{"seconds":1}`))
	require.NoError(t, sleep.ValidateInput(nil, `{"seconds":1}`))
	require.NoError(t, sleep.ValidateInput(nil, `{"seconds":600}`))
	for _, bad := range []string{
		`{}`, `{"seconds":0}`, `{"seconds":-1}`, `{"seconds":601}`, `{"seconds":1.5}`,
		`{"seconds":"10"}`, `{"seconds":null}`, `{"seconds":1,"extra":true}`, `{"seconds":1000000000000000000000}`,
	} {
		assert.Error(t, sleep.ValidateInput(nil, bad), bad)
	}
}

func TestClockToolsUseUTCAndRespectCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := NewBasicState(t.Context(), WithClockTools())
		start := time.Now().UTC()
		for _, test := range []struct {
			name, input string
			want        time.Time
		}{
			{ClockNowToolName, `{}`, start},
			{ClockSleepToolName, `{"seconds":600}`, start.Add(10 * time.Minute)},
		} {
			result := RunTool(t.Context(), state, test.name, test.input)
			require.False(t, result.IsError(), result.GetError())
			assert.Equal(t, test.want.Format(time.RFC3339), result.GetResult())
			assert.Contains(t, result.AssistantFacing(), result.GetResult())
			assert.Equal(t, test.name, result.StructuredData().ToolName)
			assert.Equal(t, test.want, result.StructuredData().Timestamp)
			assert.Equal(t, result.GetResult(), result.StructuredData().Data)
			assert.Empty(t, result.StructuredData().Outcome)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Second, cancel)
		before := time.Now()
		result := RunTool(ctx, state, ClockSleepToolName, `{"seconds":600}`)
		assert.Equal(t, time.Second, time.Since(before))
		assert.Equal(t, context.Canceled.Error(), result.GetError())
		assert.Equal(t, tooltypes.OutcomeCancelled, result.StructuredData().Outcome)
		assert.Empty(t, result.GetResult())
		assert.True(t, RunTool(ctx, state, ClockNowToolName, `{}`).IsError())
	})
}

func TestClockSleepWakesOnSteeringWithoutCancelling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := NewBasicState(t.Context(), WithClockTools())
		wake := make(chan struct{})
		ctx := tooltypes.ContextWithClockWake(t.Context(), wake)
		ctx = ContextWithCodeExecution(ctx, CodeExecutionContext{})
		start := time.Now()
		time.AfterFunc(7*time.Second, func() { close(wake) })
		var updates int
		result := RunToolWithUpdates(ctx, state, ClockSleepToolName, `{"seconds":600}`, func(tooltypes.ToolResult) {
			updates++
			assert.Equal(t, start, time.Now())
		})
		assert.Equal(t, 1, updates)
		assert.Equal(t, tooltypes.OutcomeInterruptedByUser, result.StructuredData().Outcome)
		require.False(t, result.IsError(), result.GetError())
		assert.Equal(t, 7*time.Second, time.Since(start))
		assert.Equal(t, time.Now().UTC().Format(time.RFC3339), result.GetResult())
		assert.NoError(t, ctx.Err())
	})
}

func TestClockToolsRequirePersistentCodex(t *testing.T) {
	config := llmtypes.Config{
		Provider:        "openai",
		Model:           "gpt-6.3-astra",
		ToolMode:        llmtypes.ToolModePatch,
		OpenAI:          &llmtypes.OpenAIConfig{Platform: "codex"},
		ReasoningEffort: llmtypes.ReasoningEffortPersistent,
	}
	state := NewBasicState(t.Context(), WithLLMConfig(config), WithMainTools())
	invalid := RunTool(t.Context(), state, ClockSleepToolName, `{"seconds":0}`)
	assert.Equal(t, tooltypes.OutcomeInvalidInput, invalid.StructuredData().Outcome)
	for _, name := range []string{"bash", "apply_patch", ClockNowToolName, ClockSleepToolName} {
		_, err := findTool(name, state)
		require.NoError(t, err)
	}
	config.AllowedTools = []string{ClockNowToolName}
	state = NewBasicState(t.Context(), WithLLMConfig(config))
	assert.False(t, RunTool(t.Context(), state, ClockNowToolName, `{}`).IsError())
	_, err := findTool(ClockSleepToolName, state)
	assert.Error(t, err)

	config.ReasoningEffort = "max"
	state = NewBasicState(t.Context(), WithLLMConfig(config))
	blocked := RunTool(t.Context(), state, ClockNowToolName, `{}`)
	assert.Contains(t, blocked.GetError(), "not found")
	assert.Equal(t, tooltypes.OutcomeBlocked, blocked.StructuredData().Outcome)
}
