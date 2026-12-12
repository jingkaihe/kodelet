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

func TestClockToolContracts(t *testing.T) {
	now, sleep := toolRegistry[ClockNowToolName], toolRegistry[ClockSleepToolName]
	assert.Equal(t, map[string]any{"type": "string", "format": "date-time"}, tooltypes.OutputSchemaForTool(now))
	assert.True(t, tooltypes.IsModelOnly(sleep))
	assert.Equal(t, false, tooltypes.JSONSchemaForTool(now)["additionalProperties"])
	require.NoError(t, now.ValidateInput(nil, `{}`))
	assert.Error(t, now.ValidateInput(nil, `null`))
	assert.Error(t, now.ValidateInput(nil, `{"seconds":1}`))

	schema := tooltypes.JSONSchemaForTool(sleep)
	assert.Equal(t, []any{"seconds"}, schema["required"])
	seconds := schema["properties"].(map[string]any)["seconds"].(map[string]any)
	assert.Equal(t, "integer", seconds["type"])
	assert.Equal(t, float64(1), seconds["minimum"])
	assert.Equal(t, float64(600), seconds["maximum"])
	require.NoError(t, sleep.ValidateInput(nil, `{"seconds":1}`))
	require.NoError(t, sleep.ValidateInput(nil, `{"seconds":600}`))
	for _, bad := range []string{
		`[`, `{}`, `{"seconds":0}`, `{"seconds":601}`,
		`{"seconds":1.5}`, `{"seconds":"10"}`, `{"seconds":1,"extra":true}`,
	} {
		assert.Error(t, sleep.ValidateInput(nil, bad), bad)
	}
}

func TestClockToolsUseUTCAndRespectCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := NewBasicState(t.Context())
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
			assert.Equal(t, tooltypes.StructuredToolResult{
				ToolName: test.name, Success: true, Timestamp: test.want, Data: result.GetResult(),
			}, result.StructuredData())
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Second, cancel)
		before := time.Now()
		result := RunTool(ctx, state, ClockSleepToolName, `{"seconds":600}`)
		assert.Equal(t, time.Second, time.Since(before))
		assert.Equal(t, tooltypes.OutcomeCancelled, result.StructuredData().Outcome)
		assert.Empty(t, result.GetResult())
		assert.True(t, RunTool(ctx, state, ClockNowToolName, `{}`).IsError())
	})
}

func TestClockSleepWakesOnSteeringWithoutCancelling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := NewBasicState(t.Context())
		wake := make(chan struct{})
		ctx := tooltypes.ContextWithClockWake(t.Context(), wake)
		start := time.Now()
		time.AfterFunc(7*time.Second, func() { close(wake) })
		result := RunTool(ctx, state, ClockSleepToolName, `{"seconds":600}`)
		assert.Equal(t, tooltypes.OutcomeInterruptedByUser, result.StructuredData().Outcome)
		require.False(t, result.IsError(), result.GetError())
		assert.Equal(t, 7*time.Second, time.Since(start))
		assert.Equal(t, time.Now().UTC().Format(time.RFC3339), result.GetResult())
		assert.NoError(t, ctx.Err())
	})
}

func TestClockToolsRespectAllowlist(t *testing.T) {
	config := llmtypes.Config{AllowedTools: []string{ClockNowToolName}}
	state := NewBasicState(t.Context(), WithLLMConfig(config))
	assert.False(t, RunTool(t.Context(), state, ClockNowToolName, `{}`).IsError())
	blocked := RunTool(t.Context(), state, ClockSleepToolName, `{"seconds":1}`)
	assert.Equal(t, tooltypes.OutcomeBlocked, blocked.StructuredData().Outcome)

	invalid := RunTool(t.Context(), NewBasicState(t.Context()), ClockSleepToolName, `{"seconds":0}`)
	assert.Equal(t, tooltypes.OutcomeInvalidInput, invalid.StructuredData().Outcome)
}
