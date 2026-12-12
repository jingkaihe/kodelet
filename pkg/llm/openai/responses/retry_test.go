package responses

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/gorilla/websocket"
	"github.com/jingkaihe/kodelet/pkg/llm/base"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	openai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	sdkws "github.com/openai/openai-go/v4/packages/websocket"
	openairesponses "github.com/openai/openai-go/v4/responses"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertJitteredDelay(t *testing.T, base time.Duration, actual time.Duration) {
	t.Helper()
	assert.GreaterOrEqual(t, actual, time.Duration(float64(base)*0.9))
	assert.LessOrEqual(t, actual, time.Duration(float64(base)*1.1))
}

func TestResponsesStreamRetryStateBacksOffThenFallsBackToHTTPS(t *testing.T) {
	state := newResponsesStreamRetryState()
	now := time.Now()
	err := errors.New("stream closed before response.completed")

	for retryCount, base := range []time.Duration{
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1600 * time.Millisecond,
		3200 * time.Millisecond,
	} {
		decision := state.next(err, 5, responsesSamplingRequest, true, now)
		require.True(t, decision.retry)
		assert.False(t, decision.switchToHTTPS)
		assert.Equal(t, retryCount+1, decision.attempt)
		assertJitteredDelay(t, base, decision.delay)
	}

	decision := state.next(err, 5, responsesSamplingRequest, true, now)
	require.True(t, decision.retry)
	assert.True(t, decision.switchToHTTPS, "exhausted WebSocket retries switch to HTTPS")
	assert.Zero(t, decision.delay)

	for retryCount := 1; retryCount <= 5; retryCount++ {
		decision := state.next(err, 5, responsesSamplingRequest, false, now)
		require.True(t, decision.retry, "HTTPS starts with a fresh retry budget")
		assert.Equal(t, retryCount, decision.attempt)
	}
	assert.False(t, state.next(err, 5, responsesSamplingRequest, false, now).retry)
}

func TestResponsesStreamRetryStateHonorsZeroRetries(t *testing.T) {
	state := newResponsesStreamRetryState()
	err := errors.New("stream closed")

	decision := state.next(err, 0, responsesSamplingRequest, true, time.Now())
	require.True(t, decision.retry)
	assert.True(t, decision.switchToHTTPS)
	assert.False(t, state.next(err, 0, responsesSamplingRequest, false, time.Now()).retry)
}

func TestResponsesStreamRetryStateWaitsOutConnectionFailures(t *testing.T) {
	state := newResponsesStreamRetryState()
	connectionErr := errors.Wrap(&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, "failed to connect")

	for retryCount, delay := range []time.Duration{
		5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second, 60 * time.Second,
	} {
		decision := state.next(connectionErr, 5, responsesSamplingRequest, true, time.Now())
		require.True(t, decision.retry)
		assert.True(t, decision.connection)
		assert.False(t, decision.switchToHTTPS, "connection failures do not consume the retry budget")
		assert.Equal(t, retryCount+1, decision.attempt)
		assert.Equal(t, delay, decision.delay)
	}

	decision := state.next(errors.New("stream closed"), 5, responsesSamplingRequest, true, time.Now())
	assert.Equal(t, 1, decision.attempt, "the bounded budget is untouched by connection retries")

	compactionState := newResponsesStreamRetryState()
	decision = compactionState.next(connectionErr, 5, responsesCompactionRequest, true, time.Now())
	assert.False(t, decision.connection, "compaction uses the bounded budget for connection failures")
	assertJitteredDelay(t, 200*time.Millisecond, decision.delay)
}

func TestResponsesStreamRetryStateServerDirectedFailures(t *testing.T) {
	now := time.Now()
	retryAfter := now.Add(30 * time.Second)

	state := newResponsesStreamRetryState()
	overloaded := &responseStreamEventError{code: "server_is_overloaded", message: "overloaded"}
	assert.False(t, state.next(overloaded, 5, responsesSamplingRequest, true, now).retry, "overload needs retry advice")

	overloaded.retryAfter = &retryAfter
	decision := state.next(overloaded, 5, responsesSamplingRequest, true, now)
	require.True(t, decision.retry)
	assert.Equal(t, 30*time.Second, decision.delay)

	exhausted := responsesStreamRetryState{retries: 5}
	decision = exhausted.next(overloaded, 5, responsesSamplingRequest, true, now)
	require.True(t, decision.switchToHTTPS)
	assert.Equal(t, 30*time.Second, decision.delay, "switching transport keeps the server's retry deadline")
}

func TestResponsesStreamRetryStateFallsBackForOversizedWebSocketRequests(t *testing.T) {
	state := responsesStreamRetryState{retries: 2}
	tooLarge := &responsesWebSocketMessageTooLargeError{size: 20, limit: 10}

	decision := state.next(tooLarge, 5, responsesSamplingRequest, true, time.Now())
	require.True(t, decision.retry)
	assert.True(t, decision.switchToHTTPS)
	assert.Zero(t, state.retries)

	state.retries = 3
	decision = state.next(tooLarge, 5, responsesSamplingRequest, false, time.Now())
	require.True(t, decision.retry)
	assert.False(t, decision.switchToHTTPS)
	assert.Zero(t, decision.delay)
	assert.Zero(t, state.retries)
}

func TestResponsesStreamRetryStateDoesNotReplayUncertainWebSocketWrite(t *testing.T) {
	err := errors.Wrap(&sdkws.DeliveryError{
		Cause:           syscall.ECONNRESET,
		MayHaveBeenSent: true,
	}, "failed to send Responses API websocket request")
	for _, budget := range []int{0, 5} {
		state := newResponsesStreamRetryState()
		decision := state.next(err, budget, responsesSamplingRequest, true, time.Now())
		assert.False(t, decision.retry)
		assert.False(t, decision.switchToHTTPS)
	}
}

func TestClassifyResponsesRetry(t *testing.T) {
	httpErr := func(status int, body string) error {
		return &openai.Error{StatusCode: status, Response: &http.Response{StatusCode: status, Header: http.Header{}}, Code: responsesAPIErrorCodeFromBody(body)}
	}
	tests := []struct {
		name   string
		err    error
		policy responsesRetryPolicy
	}{
		{name: "cancellation", err: errors.Wrap(context.Canceled, "stream"), policy: responsesRetryNever},
		{name: "unrecoverable", err: retry.Unrecoverable(errors.New("tool failed")), policy: responsesRetryNever},
		{name: "idle timeout", err: &responsesStreamIdleTimeoutError{transport: "websocket", timeout: time.Second}, policy: responsesRetryBackoff},
		{name: "transport timeout", err: &responsesTransportTimeoutError{operation: "connect", timeout: time.Second}, policy: responsesRetryBackoff},
		{name: "generic stream failure", err: errors.New("unexpected EOF"), policy: responsesRetryBackoff},
		{name: "oversized websocket request", err: &responsesWebSocketMessageTooLargeError{size: 2, limit: 1}, policy: responsesRetryFallbackToHTTP},
		{name: "incomplete output", err: &responseIncompleteError{reason: "max_output_tokens"}, policy: responsesRetryNever},
		{name: "content filtered output", err: &responseIncompleteError{reason: "content_filter"}, policy: responsesRetryBackoff},
		{name: "stream overload", err: &responseStreamEventError{code: "server_is_overloaded"}, policy: responsesRetryServerDirected},
		{name: "stream capacity", err: &responseStreamEventError{code: "policy_capacity_unavailable"}, policy: responsesRetryServerDirected},
		{name: "stream rate limit", err: &responseStreamEventError{code: "rate_limit_exceeded"}, policy: responsesRetryBackoff},
		{name: "stream context overflow", err: &responseStreamEventError{code: "context_length_exceeded"}, policy: responsesRetryNever},
		{name: "websocket connection limit", err: &responsesWebSocketEventError{statusCode: 400, code: "websocket_connection_limit_reached"}, policy: responsesRetryBackoff},
		{name: "websocket rate limit status", err: &responsesWebSocketEventError{statusCode: 429, code: "rate_limit_exceeded"}, policy: responsesRetryServerDirected},
		{name: "websocket usage limit", err: &responsesWebSocketEventError{statusCode: 429, code: "usage_limit_reached"}, policy: responsesRetryNever},
		{name: "http bad request", err: httpErr(http.StatusBadRequest, ""), policy: responsesRetryNever},
		{name: "http unauthorized", err: httpErr(http.StatusUnauthorized, ""), policy: responsesRetryNever},
		{name: "http rate limit", err: httpErr(http.StatusTooManyRequests, `{"error":{"code":"rate_limit_exceeded"}}`), policy: responsesRetryServerDirected},
		{name: "http quota", err: httpErr(http.StatusTooManyRequests, `{"error":{"code":"insufficient_quota"}}`), policy: responsesRetryNever},
		{name: "http server error", err: httpErr(http.StatusInternalServerError, ""), policy: responsesRetryBackoff},
		{name: "http overload", err: httpErr(http.StatusServiceUnavailable, `{"error":{"code":"server_is_overloaded"}}`), policy: responsesRetryServerDirected},
		{name: "http slow down", err: httpErr(http.StatusServiceUnavailable, `{"error":{"code":"slow_down"}}`), policy: responsesRetryBackoff},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy, _ := classifyResponsesRetry(tt.err)
			assert.Equal(t, tt.policy, policy)
		})
	}
}

func TestClassifyResponsesRetryReadsHTTPRetryAfter(t *testing.T) {
	err := &openai.Error{
		StatusCode: http.StatusTooManyRequests,
		Response:   &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"7"}}},
	}

	policy, retryAfter := classifyResponsesRetry(err)
	assert.Equal(t, responsesRetryServerDirected, policy)
	require.NotNil(t, retryAfter)
	assert.InDelta(t, 7*time.Second, time.Until(*retryAfter), float64(time.Second))
}

func TestIsResponsesConnectionFailure(t *testing.T) {
	assert.True(t, isResponsesConnectionFailure(errors.Wrap(&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, "connect")))
	assert.True(t, isResponsesConnectionFailure(&net.DNSError{Err: "no such host", Name: "chatgpt.com"}))
	assert.False(t, isResponsesConnectionFailure(&net.DNSError{Err: "timeout", IsTimeout: true}))
	assert.False(t, isResponsesConnectionFailure(&net.OpError{Op: "dial", Err: timeoutNetError{}}))
	assert.False(t, isResponsesConnectionFailure(&net.OpError{Op: "read", Err: syscall.ECONNRESET}))
	assert.False(t, isResponsesConnectionFailure(errors.New("unexpected EOF")))
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	deadline := parseRetryAfter(" 12 ", now)
	require.NotNil(t, deadline)
	assert.Equal(t, now.Add(12*time.Second), *deadline)

	deadline = parseRetryAfter(now.Add(time.Minute).Format(http.TimeFormat), now)
	require.NotNil(t, deadline)
	assert.Equal(t, now.Add(time.Minute), *deadline)

	deadline = parseRetryAfter(now.Add(-time.Minute).Format(http.TimeFormat), now)
	require.NotNil(t, deadline)
	assert.Equal(t, now, *deadline, "past dates retry immediately")

	assert.Nil(t, parseRetryAfter("soon", now))
	assert.Nil(t, parseRetryAfter("-5", now))
	assert.Nil(t, parseRetryAfter("", now))
}

func TestRetryAfterFromJSONHeaders(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name    string
		headers map[string]any
		want    time.Duration
		missing bool
	}{
		{name: "lowercase", headers: map[string]any{"retry-after": "5"}, want: 5 * time.Second},
		{name: "numeric value", headers: map[string]any{"Retry-After": float64(3)}, want: 3 * time.Second},
		{name: "last case-insensitive key wins", headers: map[string]any{"Retry-After": "5", "retry-after": "30"}, want: 30 * time.Second},
		{name: "tabs are trimmed", headers: map[string]any{"retry-after": "\t5\t"}, want: 5 * time.Second},
		{name: "invalid header value is ignored", headers: map[string]any{"retry-after": "\n5\n"}, missing: true},
		{name: "absent", headers: map[string]any{"x-request-id": "abc"}, missing: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			deadline := retryAfterFromJSONHeaders(tt.headers, now)
			if tt.missing {
				assert.Nil(t, deadline)
				return
			}
			require.NotNil(t, deadline)
			assert.Equal(t, tt.want, deadline.Sub(now))
		})
	}
}

func TestResponseStreamEventRetryAfter(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		name    string
		raw     string
		code    string
		message string
		want    time.Duration
		missing bool
	}{
		{
			name: "response failed headers",
			raw:  `{"type":"response.failed","response":{"error":{"code":"server_is_overloaded","headers":{"retry-after":"300"}}}}`,
			code: "server_is_overloaded",
			want: 300 * time.Second,
		},
		{
			name: "error event headers",
			raw:  `{"type":"error","error":{"code":"server_is_overloaded","headers":{"retry-after":"7"}}}`,
			code: "server_is_overloaded",
			want: 7 * time.Second,
		},
		{
			name: "top-level headers",
			raw:  `{"type":"error","code":"policy_capacity_unavailable","headers":{"Retry-After":"9"}}`,
			code: "policy_capacity_unavailable",
			want: 9 * time.Second,
		},
		{
			name:    "rate limit message",
			raw:     `{"type":"response.failed"}`,
			code:    "rate_limit_exceeded",
			message: "Rate limit reached. Please try again in 1.5s.",
			want:    1500 * time.Millisecond,
		},
		{
			name:    "rate limit milliseconds",
			code:    "slow_down",
			message: "Please try again in 250ms",
			want:    250 * time.Millisecond,
		},
		{
			name:    "messages are ignored for other failures",
			code:    "server_error",
			message: "Please try again in 5s",
			missing: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			deadline := responseStreamEventRetryAfter(tt.raw, tt.code, tt.message, now)
			if tt.missing {
				assert.Nil(t, deadline)
				return
			}
			require.NotNil(t, deadline)
			assert.Equal(t, tt.want, deadline.Sub(now))
		})
	}
}

func TestParseResponsesWebSocketEventErrorReadsRetryAfter(t *testing.T) {
	err := parseResponsesWebSocketEventError([]byte(`{"type":"error","status":429,"error":{"code":"rate_limit_exceeded","message":"slow down","headers":{"retry-after":"4"}}}`))

	var eventErr *responsesWebSocketEventError
	require.ErrorAs(t, err, &eventErr)
	require.NotNil(t, eventErr.retryAfter)
	assert.InDelta(t, 4*time.Second, time.Until(*eventErr.retryAfter), float64(time.Second))
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestResponsesHTTPRequestRetryOption(t *testing.T) {
	for _, tt := range []struct {
		name         string
		responses    []int
		transportErr bool
		retryAfter   string
		wantRequests int
		wantDelays   []time.Duration
	}{
		{name: "server errors retry until success", responses: []int{503, 500, 200}, wantRequests: 3, wantDelays: []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}},
		{name: "server errors stop after four retries", responses: []int{500, 500, 500, 500, 500, 500}, wantRequests: 5},
		{name: "rate limits are left to the stream retry policy", responses: []int{429, 200}, wantRequests: 1},
		{name: "client errors are not retried", responses: []int{400, 200}, wantRequests: 1},
		{name: "retry advice replaces backoff", responses: []int{503, 200}, retryAfter: "2", wantRequests: 2, wantDelays: []time.Duration{2 * time.Second}},
		{name: "transport errors retry", transportErr: true, wantRequests: 5},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			var bodies []string
			httpClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				index := int(requests.Add(1)) - 1
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				bodies = append(bodies, string(body))
				if tt.transportErr {
					return nil, errors.New("connection reset by peer")
				}
				status := tt.responses[min(index, len(tt.responses)-1)]
				header := http.Header{"Content-Type": {"application/json"}}
				if tt.retryAfter != "" {
					header.Set("Retry-After", tt.retryAfter)
				}
				return &http.Response{
					StatusCode: status,
					Header:     header,
					Body:       io.NopCloser(strings.NewReader(`{"id":"resp_1","object":"response","output":[]}`)),
					Request:    req,
				}, nil
			})}
			var delays []time.Duration
			sleep := func(_ context.Context, delay time.Duration) error {
				delays = append(delays, delay)
				return nil
			}
			client := openai.NewClient(
				option.WithHTTPClient(httpClient),
				option.WithAPIKey("test-key"),
				option.WithBaseURL("https://example.test"),
			)

			_, _ = client.Responses.New(t.Context(), openairesponses.ResponseNewParams{Model: "gpt-5.5"}, responsesHTTPRequestRetryOption(sleep)...)

			assert.Equal(t, tt.wantRequests, int(requests.Load()))
			for _, body := range bodies {
				assert.Contains(t, body, `"model":"gpt-5.5"`, "each retry replays the request body")
			}
			require.Len(t, delays, tt.wantRequests-1)
			for i, want := range tt.wantDelays {
				if tt.retryAfter != "" {
					assert.InDelta(t, want, delays[i], float64(time.Second))
				} else {
					assertJitteredDelay(t, want, delays[i])
				}
			}
		})
	}
}

func TestResponsesWebSocketTransportRejectsOversizedRequestWithoutReconnecting(t *testing.T) {
	var handshakes atomic.Int32
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handshakes.Add(1)
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, http.Header{responsesWebSocketMaxMessageBytesHeader: {"16"}})
		if !assert.NoError(t, err) {
			return
		}
		defer conn.Close()
		<-release
	}))
	t.Cleanup(server.Close)

	transport := testWebSocketTransport(server, time.Second)
	t.Cleanup(func() { _ = transport.Close() })
	paramsFactory := func(uint64) openairesponses.ResponseNewParams {
		return openairesponses.ResponseNewParams{Model: "gpt-5.5"}
	}

	for range 2 {
		_, _, err := transport.Stream(context.Background(), paramsFactory, nil, nil)
		var tooLarge *responsesWebSocketMessageTooLargeError
		require.ErrorAs(t, err, &tooLarge)
		assert.Equal(t, 16, tooLarge.limit)
	}
	assert.Equal(t, int32(1), handshakes.Load(), "an unsent request keeps the connection reusable")
}

func TestProcessMessageExchangeWaitsBetweenRetries(t *testing.T) {
	config := llmtypes.Config{Provider: "openai", Model: "gpt-5.5", OpenAI: &llmtypes.OpenAIConfig{Platform: "openai"}}
	thread := &Thread{
		Thread: base.NewThread(config, "conv-retry-delays"),
		inputItems: []openairesponses.ResponseInputItemUnionParam{
			openairesponses.ResponseInputItemParamOfMessage("hello", openairesponses.EasyInputMessageRoleUser),
		},
		storedItems: []StoredInputItem{{Type: "message", Role: "user", Content: "hello"}},
	}
	thread.SetState(tools.NewBasicState(context.Background()))
	var delays []time.Duration
	thread.retrySleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}
	attempts := 0
	thread.newStreamingFunc = func(context.Context, openairesponses.ResponseNewParams, ...option.RequestOption) *ssestream.Stream[openairesponses.ResponseStreamEventUnion] {
		attempts++
		return nil
	}
	thread.processStreamFunc = func(context.Context, *ssestream.Stream[openairesponses.ResponseStreamEventUnion], llmtypes.MessageHandler, string, llmtypes.MessageOpt) (processStreamResult, error) {
		if attempts < 3 {
			return processStreamResult{}, errors.New("stream disconnected")
		}
		return processStreamResult{responseCompleted: true}, nil
	}

	_, _, completed, err := thread.processMessageExchange(
		context.Background(),
		&llmtypes.StringCollectorHandler{Silent: true},
		"gpt-5.5",
		256,
		"system",
		llmtypes.MessageOpt{NoToolUse: true},
	)
	require.NoError(t, err)
	assert.True(t, completed)
	require.Len(t, delays, 2)
	assertJitteredDelay(t, 200*time.Millisecond, delays[0])
	assertJitteredDelay(t, 400*time.Millisecond, delays[1])
}

func TestUnwrapUnrecoverable(t *testing.T) {
	inner := errors.New("tool failed")

	assert.Same(t, inner, unwrapUnrecoverable(retry.Unrecoverable(inner)))
	assert.Same(t, inner, unwrapUnrecoverable(inner))
	assert.NoError(t, unwrapUnrecoverable(nil))
	wrapped := errors.Wrap(retry.Unrecoverable(inner), "stream")
	assert.Equal(t, wrapped, unwrapUnrecoverable(wrapped), "only a top-level marker is removed")
}

func TestResponsesRetrySleepHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	require.ErrorIs(t, responsesRetrySleep(ctx, time.Minute), context.Canceled)
	assert.Less(t, time.Since(start), time.Second)
	require.NoError(t, responsesRetrySleep(context.Background(), time.Millisecond))
}
