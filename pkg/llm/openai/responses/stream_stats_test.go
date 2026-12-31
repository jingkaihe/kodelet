package responses

import (
	"context"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	logrustest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesStreamStatsDescribeStalledStream(t *testing.T) {
	start := time.Date(2026, 11, 30, 22, 38, 0, 0, time.UTC)
	stats := newResponsesStreamStats(start)
	stats.observe(responses.ResponseStreamEventUnion{Type: "response.created", Response: responses.Response{ID: "resp_stalled"}}, start.Add(time.Second))
	stats.observe(responses.ResponseStreamEventUnion{Type: "response.reasoning_summary_text.delta"}, start.Add(5*time.Second))

	assert.Equal(t, logrus.Fields{
		"events":           2,
		"last_event":       "response.reasoning_summary_text.delta",
		"since_last_event": "3m40s",
		"max_event_gap":    "4s",
		"stream_duration":  "3m45s",
		"response_id":      "resp_stalled",
	}, stats.logFields(start.Add(225*time.Second)))
}

func TestResponsesStreamStatsDescribeStreamWithoutEvents(t *testing.T) {
	start := time.Date(2026, 11, 30, 22, 51, 30, 0, time.UTC)
	stats := newResponsesStreamStats(start)

	fields := stats.logFields(start.Add(110 * time.Second))
	assert.Equal(t, "none", fields["last_event"])
	assert.Equal(t, 0, fields["events"])
	assert.Equal(t, "1m50s", fields["since_last_event"], "silence counts from the start of reading")
	assert.NotContains(t, fields, "response_id")
}

func TestLogResponsesStreamOutcomeLevels(t *testing.T) {
	for _, tt := range []struct {
		name    string
		err     error
		level   logrus.Level
		message string
	}{
		{name: "completed", level: logrus.DebugLevel, message: "Responses stream completed"},
		{name: "cancelled", err: errors.Wrap(context.Canceled, "stream"), level: logrus.InfoLevel, message: "Responses stream cancelled"},
		{name: "failed", err: &responsesStreamIdleTimeoutError{transport: "websocket", timeout: time.Minute}, level: logrus.WarnLevel, message: "Responses stream failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			log, hook := logrustest.NewNullLogger()
			log.SetLevel(logrus.DebugLevel)
			ctx := logger.WithLogger(context.Background(), logrus.NewEntry(log))
			stats := newResponsesStreamStats(time.Now())

			logResponsesStreamOutcome(ctx, responsesSamplingRequest, "websocket", 3, stats, tt.err)

			entry := hook.LastEntry()
			require.NotNil(t, entry)
			assert.Equal(t, tt.level, entry.Level)
			assert.Equal(t, tt.message, entry.Message)
			assert.Equal(t, "websocket", entry.Data["transport"])
			assert.Equal(t, uint64(3), entry.Data["connection_generation"])
			assert.Equal(t, "sampling", entry.Data["request_kind"])
		})
	}
}

func TestProcessMessageExchangeLogsCancelledStreamPosition(t *testing.T) {
	log, hook := logrustest.NewNullLogger()
	ctx, cancel := context.WithCancel(logger.WithLogger(context.Background(), logrus.NewEntry(log)))
	defer cancel()

	config := llmtypes.Config{Provider: "openai", Model: "gpt-5.5", OpenAI: &llmtypes.OpenAIConfig{Platform: "openai"}}
	thread := &Thread{
		Thread: base.NewThread(config, "conv-cancelled-stream"),
		inputItems: []responses.ResponseInputItemUnionParam{
			responses.ResponseInputItemParamOfMessage("hello", responses.EasyInputMessageRoleUser),
		},
		storedItems: []StoredInputItem{{Type: "message", Role: "user", Content: "hello"}},
	}
	thread.SetState(tools.NewBasicState(context.Background()))
	thread.newStreamingFunc = func(context.Context, responses.ResponseNewParams, ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
		return responseStreamFromMaps(t, []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": "resp_cancelled"}},
			{"type": "response.reasoning_summary_text.delta", "delta": "Checking"},
		})
	}
	thread.processStreamFunc = func(ctx context.Context, stream *ssestream.Stream[responses.ResponseStreamEventUnion], handler llmtypes.MessageHandler, model string, opt llmtypes.MessageOpt) (processStreamResult, error) {
		result, _ := thread.readStream(ctx, stream, handler, model, opt, new(false), nil)
		cancel()
		return result, ctx.Err()
	}

	_, _, _, err := thread.processMessageExchange(ctx, &llmtypes.StringCollectorHandler{Silent: true}, "gpt-5.5", 256, "system", llmtypes.MessageOpt{NoToolUse: true})
	require.ErrorIs(t, err, context.Canceled)

	var cancelled *logrus.Entry
	for _, entry := range hook.AllEntries() {
		if entry.Message == "Responses stream cancelled" {
			cancelled = entry
		}
		assert.NotEqual(t, logrus.ErrorLevel, entry.Level, "user cancellation is not an error: %s", entry.Message)
	}
	require.NotNil(t, cancelled)
	assert.Equal(t, "resp_cancelled", cancelled.Data["response_id"])
	assert.Equal(t, "response.reasoning_summary_text.delta", cancelled.Data["last_event"])
	assert.Equal(t, 2, cancelled.Data["events"])
	assert.Equal(t, "https", cancelled.Data["transport"])
}
