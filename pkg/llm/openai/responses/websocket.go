package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jingkaihe/kodelet/pkg/auth"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	sdkws "github.com/openai/openai-go/v4/packages/websocket"
	"github.com/openai/openai-go/v4/responses"
	"github.com/pkg/errors"
)

const responsesWebSocketBetaHeaderValue = "responses_websockets=2026-02-06"

type responsesWebSocketStreamer interface {
	Stream(context.Context, responsesWebSocketParamsFactory, [][2]string, auth.HTTPAuthorizer) (*ssestream.Stream[responses.ResponseStreamEventUnion], uint64, error)
	Reset() error
	Close() error
}

type responsesWebSocketParamsFactory func(connectionGeneration uint64) responses.ResponseNewParams

type responsesWebSocketTransport struct {
	service        responses.ResponseService
	idleTimeout    time.Duration
	mu             sync.Mutex
	conn           *responsesWebSocketConnection
	nextGeneration uint64
	closed         bool
	requestPermit  chan struct{}
}

type responsesWebSocketConnection struct {
	generation uint64
	socket     *responses.ResponseConnection
	// Server-advertised outbound limit, independent of the SDK receive buffer.
	maxMessageBytes int
}

type websocketHandshakeStatusError struct {
	message    string
	statusCode int
	body       string
	err        error
	retryAfter *time.Time
}

func (e *websocketHandshakeStatusError) Error() string {
	if e == nil {
		return ""
	}
	if e.err == nil {
		return e.message
	}
	return e.message + ": " + e.err.Error()
}

func (e *websocketHandshakeStatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

type responseCreateWebSocketRequest struct {
	Params responses.ResponseNewParams
}

// MarshalJSON sends a WebSocket `response.create` event whose body mirrors the
// SDK's Responses create request. The SDK owns omitzero/union encoding, so keep
// that behavior rather than re-declaring every field with stdlib JSON tags.
func (r responseCreateWebSocketRequest) MarshalJSON() ([]byte, error) {
	body, err := r.Params.MarshalJSON()
	if err != nil {
		return nil, err
	}

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	payload["type"] = json.RawMessage(`"response.create"`)
	delete(payload, "background")
	delete(payload, "stream")
	delete(payload, "stream_options")
	return json.Marshal(payload)
}

func newResponsesWebSocketTransport(service responses.ResponseService, idleTimeout time.Duration) *responsesWebSocketTransport {
	requestPermit := make(chan struct{}, 1)
	requestPermit <- struct{}{}
	return &responsesWebSocketTransport{
		service:       service,
		idleTimeout:   idleTimeout,
		requestPermit: requestPermit,
	}
}

func (t *responsesWebSocketTransport) Stream(
	ctx context.Context,
	paramsFactory responsesWebSocketParamsFactory,
	requestHeaders [][2]string,
	authorizer auth.HTTPAuthorizer,
) (*ssestream.Stream[responses.ResponseStreamEventUnion], uint64, error) {
	if t == nil {
		return nil, 0, errors.New("responses websocket transport is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if paramsFactory == nil {
		return nil, 0, errors.New("responses websocket request factory is not initialized")
	}

	if err := t.acquireRequest(ctx); err != nil {
		return nil, 0, err
	}
	releaseRequest := true
	defer func() {
		if releaseRequest {
			t.releaseRequest()
		}
	}()

	var conn *responsesWebSocketConnection
	for {
		t.mu.Lock()
		reused := t.conn != nil
		var err error
		conn, err = t.connectionLocked(ctx, requestHeaders, authorizer)
		t.mu.Unlock()
		if err != nil {
			return nil, 0, err
		}

		params := paramsFactory(conn.generation)
		err = conn.send(ctx, params, t.idleTimeout)
		if err == nil {
			break
		}
		var tooLarge *responsesWebSocketMessageTooLargeError
		if errors.As(err, &tooLarge) {
			// A preflight rejection leaves the socket reusable.
			return nil, 0, err
		}
		t.invalidateConnection(conn)
		// The SDK reports idle disconnects on the next write. Only replace
		// a stale socket here if nothing was sent. A new generation forces
		// the factory to rebuild full input instead of reusing a parent ID.
		var delivery *sdkws.DeliveryError
		if !reused || ctx.Err() != nil || !errors.As(err, &delivery) || delivery.MayHaveBeenSent {
			return nil, 0, err
		}
	}

	releaseRequest = false
	decoder := newWebSocketStreamDecoder(ctx, conn, t, t.idleTimeout)
	return ssestream.NewStream[responses.ResponseStreamEventUnion](decoder, nil), conn.generation, nil
}

func (t *responsesWebSocketTransport) Close() error {
	return t.disconnect(true)
}

// Reset forces a fresh handshake with updated Codex window metadata.
func (t *responsesWebSocketTransport) Reset() error {
	return t.disconnect(false)
}

func (t *responsesWebSocketTransport) disconnect(permanent bool) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	t.closed = t.closed || permanent
	conn := t.conn
	t.conn = nil
	t.mu.Unlock()
	if conn != nil {
		// Do not wait for a peer close handshake on cancellation or shutdown.
		conn.socket.Abort()
	}
	return nil
}

func (t *responsesWebSocketTransport) acquireRequest(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.requestPermit:
		return nil
	}
}

func (t *responsesWebSocketTransport) releaseRequest() {
	t.requestPermit <- struct{}{}
}

func (t *responsesWebSocketTransport) connectionLocked(ctx context.Context, requestHeaders [][2]string, authorizer auth.HTTPAuthorizer) (*responsesWebSocketConnection, error) {
	if t.closed {
		return nil, errors.New("responses websocket transport is closed")
	}
	if t.conn != nil {
		return t.conn, nil
	}

	var resp *http.Response
	opts := []option.RequestOption{option.WithResponseInto(&resp), option.WithMaxRetries(0)}
	for _, header := range requestHeaders {
		opts = append(opts, option.WithHeader(header[0], header[1]))
	}
	opts = append(opts, auth.OpenAIRequestOptionsWithAuthorizer(authorizer)...)
	opts = append(opts, option.WithMiddleware(func(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		req.Header.Set("OpenAI-Beta", responsesWebSocketBetaHeaderValue)
		return next(req)
	}))

	openCtx, cancel := context.WithTimeout(ctx, responsesWebSocketConnectTimeout)
	defer cancel()
	socket, err := t.service.Connect(openCtx, responses.ResponseConnectionOptions{MaxBufferedEvents: 1600}, opts...)
	if err != nil {
		if resp == nil && isLocalTimeout(ctx, err) {
			return nil, &responsesTransportTimeoutError{
				operation: "connect Responses API websocket",
				timeout:   responsesWebSocketConnectTimeout,
				cause:     err.Error(),
			}
		}
		return nil, websocketHandshakeError(err, resp)
	}

	t.nextGeneration++
	t.conn = &responsesWebSocketConnection{
		generation:      t.nextGeneration,
		socket:          socket,
		maxMessageBytes: parseResponsesWebSocketMaxMessageBytes(resp.Header),
	}
	logger.G(ctx).WithField("generation", t.nextGeneration).Debug("connected to Responses API websocket via openai-go")
	return t.conn, nil
}

func (t *responsesWebSocketTransport) invalidateConnection(conn *responsesWebSocketConnection) {
	t.mu.Lock()
	if t.conn == conn {
		t.conn = nil
	}
	t.mu.Unlock()
	conn.socket.Abort()
}

func websocketHandshakeError(err error, resp *http.Response) error {
	if resp == nil {
		return errors.Wrap(err, "failed to connect Responses API websocket")
	}
	body := ""
	if resp.Body != nil {
		if bodyBytes, readErr := io.ReadAll(resp.Body); readErr == nil {
			body = string(bodyBytes)
		}
		_ = resp.Body.Close()
	}
	message := fmt.Sprintf("failed to connect Responses API websocket: HTTP %d", resp.StatusCode)
	if statusText := http.StatusText(resp.StatusCode); statusText != "" {
		message += " " + statusText
	}
	return &websocketHandshakeStatusError{
		message:    message,
		statusCode: resp.StatusCode,
		body:       body,
		err:        err,
		retryAfter: retryAfterFromHTTPHeader(resp.Header, time.Now()),
	}
}

func (c *responsesWebSocketConnection) send(ctx context.Context, params responses.ResponseNewParams, timeout time.Duration) error {
	data, err := (responseCreateWebSocketRequest{Params: params}).MarshalJSON()
	if err != nil {
		return errors.Wrap(err, "failed to encode Responses API websocket request")
	}
	if c.maxMessageBytes > 0 && len(data) > c.maxMessageBytes {
		return &responsesWebSocketMessageTooLargeError{size: len(data), limit: c.maxMessageBytes}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := c.socket.SendRaw(ctx, data); err != nil {
		return errors.Wrap(err, "failed to send Responses API websocket request")
	}
	logger.G(ctx).
		WithField("connection_generation", c.generation).
		WithField("incremental", params.PreviousResponseID.Valid()).
		WithField("input_items", len(params.Input.OfInputItemList)).
		Debug("sent Responses API websocket request")
	return nil
}

// The SDK owns the reader, ping/pong and event buffer. Adapt just one turn
// to the same stream consumed by the HTTPS response and compaction handlers.
type webSocketStreamDecoder struct {
	ctx         context.Context
	conn        *responsesWebSocketConnection
	transport   *responsesWebSocketTransport
	idleTimeout time.Duration
	event       ssestream.Event
	err         error
	done        bool
	stopCancel  func() bool
	finishOnce  sync.Once
}

func newWebSocketStreamDecoder(ctx context.Context, conn *responsesWebSocketConnection, transport *responsesWebSocketTransport, idleTimeout time.Duration) ssestream.Decoder {
	d := &webSocketStreamDecoder{ctx: ctx, conn: conn, transport: transport, idleTimeout: idleTimeout}
	// RecvRaw cancellation stops only the wait. Discard any unfinished
	// response, even when the caller cancels between calls to Next.
	d.stopCancel = context.AfterFunc(ctx, func() { d.finish(true) })
	return d
}

func (d *webSocketStreamDecoder) Next() bool {
	if d.err != nil || d.done {
		return false
	}
	ctx := d.ctx
	if d.idleTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.idleTimeout)
		defer cancel()
	}
	data, err := d.conn.socket.RecvRaw(ctx)
	if err != nil {
		switch {
		case d.ctx.Err() != nil:
			d.err = d.ctx.Err()
		case errors.Is(err, context.DeadlineExceeded):
			d.err = &responsesStreamIdleTimeoutError{transport: "websocket", timeout: d.idleTimeout}
		default:
			d.err = errors.Wrap(err, "failed to read Responses API websocket event")
		}
		d.finish(true)
		return false
	}

	d.event = ssestream.Event{Data: bytes.TrimSpace(data)}
	switch classifyWebSocketResponseEvent(d.event.Data) {
	case webSocketResponseCompleted:
		d.done = true
		d.finish(false)
	case webSocketResponseFailed:
		d.done = true
		d.finish(true)
		if eventErr := parseResponsesWebSocketEventError(d.event.Data); eventErr != nil {
			d.err = eventErr
			return false
		}
	}
	return true
}

type webSocketResponseDisposition int

const (
	webSocketResponseInProgress webSocketResponseDisposition = iota
	webSocketResponseCompleted
	webSocketResponseFailed
)

func classifyWebSocketResponseEvent(data []byte) webSocketResponseDisposition {
	var payload struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return webSocketResponseInProgress
	}
	switch payload.Type {
	case "response.completed":
		return webSocketResponseCompleted
	case "response.incomplete", "response.failed", "error":
		return webSocketResponseFailed
	default:
		return webSocketResponseInProgress
	}
}

type responsesWebSocketEventError struct {
	statusCode int
	code       string
	message    string
	body       string
	retryAfter *time.Time
}

func (e *responsesWebSocketEventError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.message) != "" {
		return e.message
	}
	if strings.TrimSpace(e.code) != "" {
		return e.code
	}
	return "Responses API websocket error"
}

func parseResponsesWebSocketEventError(data []byte) error {
	var payload struct {
		Type       string `json:"type"`
		Status     int    `json:"status"`
		StatusCode int    `json:"status_code"`
		Code       string `json:"code"`
		Message    string `json:"message"`
		Error      struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &payload); err != nil || payload.Type != "error" {
		return nil
	}
	statusCode := payload.Status
	if statusCode == 0 {
		statusCode = payload.StatusCode
	}
	code := firstNonEmpty(payload.Code, payload.Error.Code)
	message := firstNonEmpty(payload.Message, payload.Error.Message)
	return &responsesWebSocketEventError{
		statusCode: statusCode,
		code:       code,
		message:    message,
		body:       string(data),
		retryAfter: responseStreamEventRetryAfter(string(data), code, message, time.Now()),
	}
}

func (d *webSocketStreamDecoder) Event() ssestream.Event {
	return d.event
}

func (d *webSocketStreamDecoder) Close() error {
	d.stopCancel()
	d.finish(true)
	return nil
}

func (d *webSocketStreamDecoder) Err() error {
	return d.err
}

func (d *webSocketStreamDecoder) finish(invalidate bool) {
	d.finishOnce.Do(func() {
		if invalidate {
			d.transport.invalidateConnection(d.conn)
		}
		d.transport.releaseRequest()
	})
}
