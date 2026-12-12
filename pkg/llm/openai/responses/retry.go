package responses

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/avast/retry-go/v4"
	openai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	sdkws "github.com/openai/openai-go/v4/packages/websocket"
	"github.com/pkg/errors"
)

// Stream retries back off from 200ms, connection failures wait between 5s and
// 60s, and each HTTP request is retried up to four times before streaming.
const (
	responsesRetryInitialDelay           = 200 * time.Millisecond
	responsesConnectionRetryInitialDelay = 5 * time.Second
	responsesConnectionRetryMaxDelay     = 60 * time.Second
	responsesHTTPRequestMaxRetries       = 4
	// Requests above this server-advertised WebSocket size go over HTTPS.
	responsesWebSocketMaxMessageBytesHeader = "x-codex-websocket-max-message-bytes"
)

// responsesRetryPolicy classifies how a failed Responses request may be retried.
type responsesRetryPolicy int

const (
	// responsesRetryNever marks terminal failures.
	responsesRetryNever responsesRetryPolicy = iota
	// responsesRetryServerDirected retries only when the server supplies Retry-After advice.
	responsesRetryServerDirected
	// responsesRetryBackoff retries after server advice or exponential backoff.
	responsesRetryBackoff
	// responsesRetryFallbackToHTTP retries over HTTPS because WebSocket cannot carry the request.
	responsesRetryFallbackToHTTP
)

// responsesRequestKind distinguishes sampling from remote compaction. Only
// sampling waits out connection failures.
type responsesRequestKind string

const (
	responsesSamplingRequest   responsesRequestKind = "sampling"
	responsesCompactionRequest responsesRequestKind = "remote compaction v2"
)

// responsesStreamRetryState tracks retries for one model request.
type responsesStreamRetryState struct {
	retries              int
	connectionRetries    int
	connectionRetryDelay time.Duration
}

func newResponsesStreamRetryState() responsesStreamRetryState {
	return responsesStreamRetryState{connectionRetryDelay: responsesConnectionRetryInitialDelay}
}

// responsesRetryDecision describes how to continue after a failed attempt.
type responsesRetryDecision struct {
	retry bool
	delay time.Duration
	// switchToHTTPS disables WebSocket for the rest of the thread before retrying.
	switchToHTTPS bool
	// connection marks an unbounded wait for a failed network connection.
	connection bool
	// attempt is the bounded retry number or the connection retry number.
	attempt int
}

// next decides how to continue after err: terminal failures stop, connection
// failures wait indefinitely while sampling, exhausted WebSocket retries
// switch to HTTPS with a fresh budget, and other failures back off.
func (s *responsesStreamRetryState) next(
	err error,
	maxRetries int,
	kind responsesRequestKind,
	usingWebSocket bool,
	now time.Time,
) responsesRetryDecision {
	policy, retryAfter := classifyResponsesRetry(err)
	retryCount := s.retries + 1
	delay, ok := responsesRetryDelay(policy, retryAfter, retryCount, now)
	if !ok {
		return responsesRetryDecision{}
	}

	if kind == responsesSamplingRequest && isResponsesConnectionFailure(err) {
		connectionDelay := s.connectionRetryDelay
		s.connectionRetries++
		s.connectionRetryDelay = min(connectionDelay*2, responsesConnectionRetryMaxDelay)
		return responsesRetryDecision{
			retry:      true,
			delay:      connectionDelay,
			connection: true,
			attempt:    s.connectionRetries,
		}
	}

	requiresFallback := policy == responsesRetryFallbackToHTTP
	if (requiresFallback || s.retries >= maxRetries) && usingWebSocket {
		s.retries = 0
		// Changing transport must not bypass the server's retry deadline.
		return responsesRetryDecision{
			retry:         true,
			delay:         remainingRetryAfter(retryAfter, now),
			switchToHTTPS: true,
		}
	}
	if requiresFallback {
		s.retries = 0
		return responsesRetryDecision{retry: true}
	}
	if s.retries < maxRetries {
		s.retries = retryCount
		return responsesRetryDecision{retry: true, delay: delay, attempt: retryCount}
	}
	return responsesRetryDecision{}
}

// responsesRetryDelay returns the wait before a retry, or false for a terminal
// failure. Server advice takes precedence over local backoff.
func responsesRetryDelay(policy responsesRetryPolicy, retryAfter *time.Time, retryCount int, now time.Time) (time.Duration, bool) {
	switch policy {
	case responsesRetryServerDirected:
		if retryAfter == nil {
			return 0, false
		}
		return remainingRetryAfter(retryAfter, now), true
	case responsesRetryBackoff, responsesRetryFallbackToHTTP:
		if retryAfter != nil {
			return remainingRetryAfter(retryAfter, now), true
		}
		return responsesRetryBackoffDelay(retryCount), true
	default:
		return 0, false
	}
}

// responsesRetryBackoffDelay starts at 200ms and doubles per retry with ±10%
// jitter. Retries zero and one both use the initial delay.
func responsesRetryBackoffDelay(retryCount int) time.Duration {
	exponent := float64(max(retryCount-1, 0))
	delay := float64(responsesRetryInitialDelay) * math.Pow(2, exponent) * (0.9 + rand.Float64()*0.2)
	if delay >= math.MaxInt64 {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(delay)
}

func remainingRetryAfter(retryAfter *time.Time, now time.Time) time.Duration {
	if retryAfter == nil {
		return 0
	}
	return max(retryAfter.Sub(now), 0)
}

// classifyResponsesRetry maps a failed Responses attempt to its retry policy
// and returns any server retry deadline.
func classifyResponsesRetry(err error) (responsesRetryPolicy, *time.Time) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || !retry.IsRecoverable(err) {
		return responsesRetryNever, nil
	}

	// A write that may have reached the server must not be replayed over
	// either transport, even when its underlying network error is retryable.
	var delivery *sdkws.DeliveryError
	if errors.As(err, &delivery) && delivery.MayHaveBeenSent {
		return responsesRetryNever, nil
	}

	var tooLarge *responsesWebSocketMessageTooLargeError
	if errors.As(err, &tooLarge) {
		return responsesRetryFallbackToHTTP, nil
	}

	var incompleteErr *responseIncompleteError
	if errors.As(err, &incompleteErr) {
		if normalizeResponsesErrorCode(incompleteErr.reason) == "content_filter" {
			return responsesRetryBackoff, nil
		}
		return responsesRetryNever, nil
	}

	var streamEventErr *responseStreamEventError
	if errors.As(err, &streamEventErr) {
		return responsesStreamFailurePolicy(streamEventErr.code), streamEventErr.retryAfter
	}

	var eventErr *responsesWebSocketEventError
	if errors.As(err, &eventErr) {
		code := normalizeResponsesErrorCode(eventErr.code)
		if code == "websocket_connection_limit_reached" || code == "previous_response_not_found" {
			return responsesRetryBackoff, eventErr.retryAfter
		}
		if eventErr.statusCode == 0 {
			return responsesStreamFailurePolicy(code), eventErr.retryAfter
		}
		return responsesHTTPFailurePolicy(eventErr.statusCode, code), eventErr.retryAfter
	}

	var statusErr *websocketHandshakeStatusError
	if errors.As(err, &statusErr) {
		code := responsesAPIErrorCodeFromBody(statusErr.body)
		policy := responsesHTTPFailurePolicy(statusErr.statusCode, code)
		// Kodelet has always retried failed handshakes other than 400 and 429,
		// because they are not specific to the request being sent.
		if policy == responsesRetryNever && statusErr.statusCode != http.StatusBadRequest && !isPermanentResponsesErrorCode(code) {
			policy = responsesRetryBackoff
		}
		return policy, statusErr.retryAfter
	}

	var streamErr *ssestream.StreamError
	if errors.As(err, &streamErr) {
		return responsesStreamFailurePolicy(responsesAPIErrorCodeFromBody(string(streamErr.Event.Data))), nil
	}

	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		code := firstNonEmpty(apiErr.Code, responsesAPIErrorCodeFromBody(apiErr.RawJSON()))
		var header http.Header
		if apiErr.Response != nil {
			header = apiErr.Response.Header
		}
		return responsesHTTPFailurePolicy(apiErr.StatusCode, code), retryAfterFromHTTPHeader(header, time.Now())
	}

	return responsesRetryBackoff, nil
}

// responsesStreamFailurePolicy classifies statusless failures reported inside
// a stream, such as response.failed and error events.
func responsesStreamFailurePolicy(code string) responsesRetryPolicy {
	code = normalizeResponsesErrorCode(code)
	switch {
	case isPermanentResponsesErrorCode(code):
		return responsesRetryNever
	case code == "server_is_overloaded" || code == "policy_capacity_unavailable":
		return responsesRetryServerDirected
	default:
		return responsesRetryBackoff
	}
}

// responsesHTTPFailurePolicy classifies failures that carry an HTTP status.
func responsesHTTPFailurePolicy(statusCode int, code string) responsesRetryPolicy {
	code = normalizeResponsesErrorCode(code)
	if isPermanentResponsesErrorCode(code) {
		return responsesRetryNever
	}
	if statusCode == http.StatusServiceUnavailable {
		switch code {
		case "server_is_overloaded", "policy_capacity_unavailable":
			return responsesRetryServerDirected
		case "slow_down":
			return responsesRetryBackoff
		}
	}

	switch {
	case statusCode == 0:
		return responsesRetryBackoff
	case statusCode == http.StatusBadRequest:
		return responsesRetryNever
	case statusCode == http.StatusTooManyRequests:
		return responsesRetryServerDirected
	case statusCode >= http.StatusInternalServerError, statusCode == http.StatusRequestTimeout, statusCode == http.StatusConflict:
		return responsesRetryBackoff
	default:
		return responsesRetryNever
	}
}

func normalizeResponsesErrorCode(code string) string {
	return strings.ToLower(strings.TrimSpace(code))
}

// isResponsesConnectionFailure reports a failure to reach the server at all,
// which sampling waits out without consuming the retry budget.
func isResponsesConnectionFailure(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return !dnsErr.IsTimeout
	}
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial" && !opErr.Timeout()
}

// retryAfterFromHTTPHeader reads Retry-After as delay seconds or an HTTP date.
func retryAfterFromHTTPHeader(header http.Header, now time.Time) *time.Time {
	if header == nil {
		return nil
	}
	values := header.Values("Retry-After")
	if len(values) == 0 {
		return nil
	}
	return parseRetryAfter(values[len(values)-1], now)
}

// retryAfterFromJSONHeaders reads Retry-After from headers forwarded inside a
// streamed error. Invalid header values are ignored and the last
// case-insensitive match in key order wins.
func retryAfterFromJSONHeaders(headers map[string]any, now time.Time) *time.Time {
	var value string
	for _, key := range slices.Sorted(maps.Keys(headers)) {
		if !strings.EqualFold(key, "retry-after") {
			continue
		}
		var candidate string
		switch typed := headers[key].(type) {
		case string:
			candidate = typed
		case float64:
			candidate = strconv.FormatFloat(typed, 'f', -1, 64)
		default:
			continue
		}
		if strings.ContainsFunc(candidate, func(r rune) bool { return r != '\t' && unicode.IsControl(r) }) {
			continue
		}
		value = candidate
	}
	if value == "" {
		return nil
	}
	return parseRetryAfter(value, now)
}

func parseRetryAfter(value string, now time.Time) *time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	var deadline time.Time
	if strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		seconds, err := strconv.ParseInt(value, 10, 64)
		if err != nil || seconds > int64(math.MaxInt64/time.Second) {
			return nil
		}
		deadline = now.Add(time.Duration(seconds) * time.Second)
	} else {
		date, err := http.ParseTime(value)
		if err != nil {
			return nil
		}
		deadline = date
		if deadline.Before(now) {
			deadline = now
		}
	}
	return &deadline
}

var responsesRateLimitRetryPattern = regexp.MustCompile(`(?i)try again in\s*(\d+(?:\.\d+)?)\s*(s|ms|seconds?)`)

// retryAfterFromRateLimitMessage parses advice such as "try again in 2.5s",
// which is honoured only for rate-limit failures.
func retryAfterFromRateLimitMessage(message string, now time.Time) *time.Time {
	matches := responsesRateLimitRetryPattern.FindStringSubmatch(message)
	if len(matches) != 3 {
		return nil
	}
	value, err := strconv.ParseFloat(matches[1], 64)
	if err != nil {
		return nil
	}
	unit := strings.ToLower(matches[2])
	var delay time.Duration
	if unit == "ms" {
		delay = time.Duration(value) * time.Millisecond
	} else {
		delay = time.Duration(value * float64(time.Second))
	}
	deadline := now.Add(delay)
	return &deadline
}

// responseStreamEventRetryAfter extracts retry advice from a failed stream
// event: response.failed carries headers in response.error, while error events
// carry them in error or at the top level.
func responseStreamEventRetryAfter(raw string, code string, message string, now time.Time) *time.Time {
	var payload struct {
		Headers map[string]any `json:"headers"`
		Error   struct {
			Headers map[string]any `json:"headers"`
		} `json:"error"`
		Response struct {
			Error struct {
				Headers map[string]any `json:"headers"`
			} `json:"error"`
		} `json:"response"`
	}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &payload)
	}
	for _, headers := range []map[string]any{payload.Response.Error.Headers, payload.Error.Headers, payload.Headers} {
		if retryAfter := retryAfterFromJSONHeaders(headers, now); retryAfter != nil {
			return retryAfter
		}
	}
	switch normalizeResponsesErrorCode(code) {
	case "rate_limit_exceeded", "slow_down":
		return retryAfterFromRateLimitMessage(message, now)
	default:
		return nil
	}
}

// responseIncompleteError reports a response the server ended before
// completion. Repeating the request would usually stop at the same point, so
// only content-filter interruptions are retried.
type responseIncompleteError struct {
	operation string
	reason    string
}

func (e *responseIncompleteError) Error() string {
	if e == nil {
		return ""
	}
	message := "response incomplete: " + e.reason
	if e.operation != "" {
		message = e.operation + " " + message
	}
	return message
}

// responsesWebSocketMessageTooLargeError reports a request above the server's
// advertised WebSocket message limit. Such requests are retried over HTTPS.
type responsesWebSocketMessageTooLargeError struct {
	size  int
	limit int
}

func (e *responsesWebSocketMessageTooLargeError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("Responses API websocket request is %d bytes, above the server limit of %d bytes", e.size, e.limit)
}

func parseResponsesWebSocketMaxMessageBytes(header http.Header) int {
	if header == nil {
		return 0
	}
	limit, err := strconv.Atoi(strings.TrimSpace(header.Get(responsesWebSocketMaxMessageBytesHeader)))
	if err != nil || limit <= 0 {
		return 0
	}
	return limit
}

// unwrapUnrecoverable removes a top-level retry.Unrecoverable marker so callers
// see the underlying failure.
func unwrapUnrecoverable(err error) error {
	if err == nil || retry.IsRecoverable(err) {
		return err
	}
	if inner := errors.Unwrap(err); inner != nil && retry.IsRecoverable(inner) {
		return inner
	}
	return err
}

// responsesRetrySleep waits for a retry delay unless ctx ends first.
func responsesRetrySleep(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// responsesHTTPRequestRetryOption replaces the SDK's request retries: up to
// four retries for 5xx responses and transport errors, but not 429, waiting
// for Retry-After or the 200ms exponential backoff.
func responsesHTTPRequestRetryOption(sleep func(context.Context, time.Duration) error) []option.RequestOption {
	return []option.RequestOption{
		option.WithMaxRetries(0),
		option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
			for retryCount := 0; ; retryCount++ {
				if retryCount > 0 && req.GetBody != nil {
					body, err := req.GetBody()
					if err != nil {
						return nil, errors.Wrap(err, "failed to replay Responses API request body")
					}
					req.Body = body
				}
				resp, err := next(req)
				if retryCount >= responsesHTTPRequestMaxRetries || !shouldRetryResponsesHTTPRequest(req, resp, err) {
					return resp, err
				}

				delay := responsesRetryBackoffDelay(retryCount + 1)
				if resp != nil {
					if retryAfter := retryAfterFromHTTPHeader(resp.Header, time.Now()); retryAfter != nil {
						delay = remainingRetryAfter(retryAfter, time.Now())
					}
					if resp.Body != nil {
						_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
						_ = resp.Body.Close()
					}
				}
				if err := sleep(req.Context(), delay); err != nil {
					return nil, err
				}
			}
		}),
	}
}

func shouldRetryResponsesHTTPRequest(req *http.Request, resp *http.Response, err error) bool {
	if req.Context().Err() != nil {
		return false
	}
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return false
	}
	if err != nil {
		return true
	}
	return resp != nil && resp.StatusCode >= http.StatusInternalServerError
}
