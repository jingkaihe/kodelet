package responses

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	openai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	openairesponses "github.com/openai/openai-go/v4/responses"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIdleTimeoutBodyReportsStalledStream(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	body := newIdleTimeoutBody(reader, 50*time.Millisecond)
	t.Cleanup(func() { _ = body.Close() })

	go func() {
		_, _ = writer.Write([]byte("data: first\n\n"))
	}()

	buf := make([]byte, 64)
	n, err := body.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "data: first\n\n", string(buf[:n]))

	_, err = body.Read(buf)
	var idleErr *responsesStreamIdleTimeoutError
	require.ErrorAs(t, err, &idleErr)
	assert.Equal(t, "https", idleErr.transport)
	assert.Equal(t, 50*time.Millisecond, idleErr.timeout)
}

func TestIdleTimeoutBodyResetsOnProgress(t *testing.T) {
	reader, writer := io.Pipe()
	body := newIdleTimeoutBody(reader, 80*time.Millisecond)
	t.Cleanup(func() { _ = body.Close() })

	go func() {
		for range 5 {
			time.Sleep(30 * time.Millisecond)
			_, _ = writer.Write([]byte("x"))
		}
		_ = writer.Close()
	}()

	data, err := io.ReadAll(body)
	require.NoError(t, err, "steady progress must not trip the idle timeout")
	assert.Equal(t, "xxxxx", string(data))
}

func TestIsLocalTimeout(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	assert.True(t, isLocalTimeout(context.Background(), context.DeadlineExceeded))
	assert.True(t, isLocalTimeout(context.Background(), errors.Wrap(timeoutNetError{}, "dial")))
	assert.False(t, isLocalTimeout(context.Background(), errors.New("connection refused")))
	assert.False(t, isLocalTimeout(cancelled, context.DeadlineExceeded), "caller cancellation is not a transport timeout")
}

func TestResponsesTransportTimeoutErrorIsRetryable(t *testing.T) {
	err := &responsesTransportTimeoutError{operation: "connect Responses API websocket", timeout: time.Second}

	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.True(t, isRetryableResponsesStreamError(err))
	assert.True(t, isRetryableResponsesStreamError(&responsesStreamIdleTimeoutError{transport: "websocket", timeout: time.Second}))
}

func TestResponsesWebSocketTransportTimesOutIdleStream(t *testing.T) {
	var handshakes atomic.Int32
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer conn.Close()
		handshakes.Add(1)
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_stalled"}}`)); err != nil {
			return
		}
		<-release
	}))
	t.Cleanup(server.Close)

	transport := testWebSocketTransport(server, 50*time.Millisecond)
	t.Cleanup(func() { _ = transport.Close() })
	paramsFactory := func(uint64) openairesponses.ResponseNewParams {
		return openairesponses.ResponseNewParams{Model: "gpt-5.5"}
	}

	stream, firstGeneration, err := transport.Stream(context.Background(), paramsFactory, nil, nil)
	require.NoError(t, err)
	require.True(t, stream.Next())
	assert.Equal(t, "response.created", stream.Current().Type)
	assert.False(t, stream.Next())
	var idleErr *responsesStreamIdleTimeoutError
	require.ErrorAs(t, stream.Err(), &idleErr)
	assert.Equal(t, "websocket", idleErr.transport)
	require.NoError(t, stream.Close())

	second, secondGeneration, err := transport.Stream(t.Context(), paramsFactory, nil, nil)
	require.NoError(t, err)
	require.True(t, second.Next())
	assert.Equal(t, "response.created", second.Current().Type)
	require.NoError(t, second.Close())
	assert.NotEqual(t, firstGeneration, secondGeneration, "a stalled connection must not be reused")
	assert.Equal(t, int32(2), handshakes.Load())
}

func TestProcessMessageExchangeRetriesStalledHTTPSStream(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		require.True(t, ok)
		if attempt == 1 {
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stalled\"}}\n\n")
			flusher.Flush()
			<-r.Context().Done()
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"msg_done\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\",\"annotations\":[]}]}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_done\",\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"input_tokens_details\":{\"cached_tokens\":0},\"output_tokens\":1,\"output_tokens_details\":{\"reasoning_tokens\":0},\"total_tokens\":2}}}\n\n")
		flusher.Flush()
	}))
	t.Cleanup(server.Close)

	client := openai.NewClient(
		option.WithHTTPClient(server.Client()),
		option.WithBaseURL(server.URL),
		option.WithAPIKey("test-key"),
		option.WithMaxRetries(0),
	)
	config := llmtypes.Config{
		Provider: "openai",
		Model:    "gpt-5.5",
		Retry:    llmtypes.RetryConfig{Attempts: 2, InitialDelay: 1, MaxDelay: 1, BackoffType: "fixed"},
		OpenAI: &llmtypes.OpenAIConfig{
			Platform:          "openai",
			BaseURL:           server.URL,
			StreamIdleTimeout: 100 * time.Millisecond,
		},
	}
	thread := &Thread{
		Thread: base.NewThread(config, "conv-stalled-https"),
		client: &client,
		inputItems: []openairesponses.ResponseInputItemUnionParam{
			openairesponses.ResponseInputItemParamOfMessage("hello", openairesponses.EasyInputMessageRoleUser),
		},
		storedItems: []StoredInputItem{{Type: "message", Role: "user", Content: "hello"}},
	}
	thread.SetState(tools.NewBasicState(context.Background()))
	thread.newStreamingFunc = client.Responses.NewStreaming

	output, _, completed, err := thread.processMessageExchange(
		context.Background(),
		&llmtypes.StringCollectorHandler{Silent: true},
		"gpt-5.5",
		256,
		"system",
		llmtypes.MessageOpt{NoToolUse: true},
	)
	require.NoError(t, err)
	assert.True(t, completed)
	assert.Equal(t, "done", output)
	assert.Equal(t, int32(2), requests.Load(), "the stalled stream must be abandoned and retried")
}

type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "i/o timeout" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }
