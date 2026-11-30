package responses

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/openai/openai-go/v3/option"
	"github.com/pkg/errors"
)

// responsesWebSocketConnectTimeout matches Codex's default WebSocket connect timeout.
const responsesWebSocketConnectTimeout = 15 * time.Second

// responsesStreamIdleTimeoutError reports a Responses stream that delivered no
// event within the configured idle timeout. Like Codex's idle-timeout stream
// error, it is retryable: the connection is discarded and the request resent.
type responsesStreamIdleTimeoutError struct {
	transport string
	timeout   time.Duration
}

func (e *responsesStreamIdleTimeoutError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("idle timeout waiting for Responses API %s event after %s", e.transport, e.timeout)
}

// responsesTransportTimeoutError reports a local transport timeout. It
// deliberately does not unwrap to context.DeadlineExceeded, which is reserved
// for caller cancellation and is never retried.
type responsesTransportTimeoutError struct {
	operation string
	timeout   time.Duration
	cause     string
}

func (e *responsesTransportTimeoutError) Error() string {
	if e == nil {
		return ""
	}
	message := fmt.Sprintf("timed out after %s waiting to %s", e.timeout, e.operation)
	if e.cause != "" {
		message += ": " + e.cause
	}
	return message
}

// isLocalTimeout reports whether err is a transport timeout raised while the
// caller's context is still live.
func isLocalTimeout(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// responsesStreamIdleTimeoutOption applies the stream idle timeout to an HTTP
// Responses stream once its successful response headers arrive, matching
// Codex's per-event idle timeout for SSE.
func responsesStreamIdleTimeoutOption(timeout time.Duration) option.RequestOption {
	return option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		resp, err := next(req)
		if err != nil || timeout <= 0 || resp == nil || resp.Body == nil {
			return resp, err
		}
		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			return resp, err
		}
		resp.Body = newIdleTimeoutBody(resp.Body, timeout)
		return resp, err
	})
}

// idleTimeoutBody closes a streaming response body when no bytes arrive within
// the idle timeout. The blocked read then reports a retryable idle timeout.
type idleTimeoutBody struct {
	body     io.ReadCloser
	timeout  time.Duration
	timer    *time.Timer
	timedOut atomic.Bool
}

func newIdleTimeoutBody(body io.ReadCloser, timeout time.Duration) *idleTimeoutBody {
	idleBody := &idleTimeoutBody{body: body, timeout: timeout}
	idleBody.timer = time.AfterFunc(timeout, func() {
		idleBody.timedOut.Store(true)
		_ = body.Close()
	})
	return idleBody
}

func (b *idleTimeoutBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if b.timedOut.Load() {
		return n, &responsesStreamIdleTimeoutError{transport: "https", timeout: b.timeout}
	}
	if n > 0 {
		b.timer.Reset(b.timeout)
	}
	return n, err
}

func (b *idleTimeoutBody) Close() error {
	b.timer.Stop()
	return b.body.Close()
}
