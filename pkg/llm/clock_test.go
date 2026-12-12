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
	newBase := func(provider, id string) *base.Thread {
		thread := base.NewThread(llmtypes.Config{Provider: provider}, id)
		thread.SetStorage(base.Storage{Steering: store})
		return thread
	}
	for _, thread := range []llmtypes.Thread{
		&anthropic.Thread{Thread: newBase("anthropic", "anthropic")},
		&google.Thread{Thread: newBase("google", "google")},
		&openai.Thread{Thread: newBase("openai", "chat")},
		&responses.Thread{Thread: newBase("openai", "responses")},
	} {
		t.Run(thread.GetConversationID(), func(t *testing.T) {
			thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(thread.GetConfig())))
			manifest, err := base.OpenEnvironment(t.Context(), thread)
			require.NoError(t, err)
			defer func() { assert.NoError(t, base.CloseEnvironment(t.Context(), thread)) }()
			assert.Contains(t, manifest.ToolNames(), tools.ClockNowToolName)
			assert.Contains(t, manifest.ToolNames(), tools.ClockSleepToolName)

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			_, err = store.Enqueue(ctx, thread.GetConversationID(), "change direction", nil)
			require.NoError(t, err)
			result := base.ExecuteEnvironmentToolWithHandler(ctx, thread, renderers.NewRendererRegistry(),
				tools.ClockSleepToolName, `{"seconds":600}`, "wait", nil)
			require.NoError(t, result.Err)
			require.NoError(t, ctx.Err())
			require.True(t, result.StructuredResult.Success)
			assert.Equal(t, tooltypes.OutcomeInterruptedByUser, result.StructuredResult.Outcome)

			pending, err := store.Consume(ctx, thread.GetConversationID())
			require.NoError(t, err)
			require.Len(t, pending, 1)
			assert.Equal(t, "change direction", pending[0].Content)
		})
	}
}
