package llm

import (
	"context"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/llm/anthropic"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/llm/google"
	"github.com/jingkaihe/kodelet/pkg/llm/openai"
	"github.com/jingkaihe/kodelet/pkg/llm/openai/responses"
	"github.com/jingkaihe/kodelet/pkg/steer"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClockSleepWakesOnSteeringAcrossProviders(t *testing.T) {
	store := steer.NewStore(dbtest.OpenTemp(t))
	newBase := func(provider, id string, mode llmtypes.ToolMode) *base.Thread {
		// The default auto setting omits clock tools for Anthropic and Google.
		config := llmtypes.Config{Provider: provider, ToolMode: mode, ClockTools: llmtypes.ClockToolsOn}
		thread := base.NewThread(config, id)
		thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(config), tools.WithMainTools()))
		thread.SetStorage(base.Storage{Steering: store})
		return thread
	}
	for _, thread := range []llmtypes.Thread{
		&anthropic.Thread{Thread: newBase("anthropic", "anthropic", llmtypes.ToolModeFull)},
		&google.Thread{Thread: newBase("google", "google", llmtypes.ToolModeFull)},
		&openai.Thread{Thread: newBase("openai", "chat", llmtypes.ToolModePatch)},
		&responses.Thread{Thread: newBase("openai", "responses", llmtypes.ToolModePatch)},
	} {
		t.Run(thread.GetConversationID(), func(t *testing.T) {
			manifest, err := base.OpenEnvironment(t.Context(), thread)
			require.NoError(t, err)
			defer func() { assert.NoError(t, base.CloseEnvironment(t.Context(), thread)) }()
			assert.Contains(t, manifest.ToolNames(), tools.ClockNowToolName)
			assert.Contains(t, manifest.ToolNames(), tools.ClockSleepToolName)

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			_, err = store.Enqueue(ctx, thread.GetConversationID(), "change direction", nil)
			require.NoError(t, err)
			result := base.ExecuteEnvironmentTool(ctx, thread, renderers.NewRendererRegistry(),
				tools.ClockSleepToolName, `{"seconds":600}`, "wait")
			require.NoError(t, result.Err)
			assert.Equal(t, tooltypes.OutcomeInterruptedByUser, result.StructuredResult.Outcome)
		})
	}
}
