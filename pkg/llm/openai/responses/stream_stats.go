package responses

import (
	"context"
	"time"

	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/openai/openai-go/v3/responses"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// responsesStreamStats records event timing for one Responses stream so a
// stalled or cancelled request shows where it stopped.
type responsesStreamStats struct {
	startedAt     time.Time
	lastEventAt   time.Time
	lastEventType string
	responseID    string
	events        int
	maxGap        time.Duration
}

func newResponsesStreamStats(now time.Time) responsesStreamStats {
	return responsesStreamStats{startedAt: now}
}

// observe records an event received at now. The first gap is the wait from the
// start of reading until the first event.
func (s *responsesStreamStats) observe(event responses.ResponseStreamEventUnion, now time.Time) {
	if s.startedAt.IsZero() {
		s.startedAt = now
	}
	previous := s.lastEventAt
	if previous.IsZero() {
		previous = s.startedAt
	}
	s.maxGap = max(s.maxGap, now.Sub(previous))
	s.lastEventAt = now
	s.lastEventType = event.Type
	s.events++
	if event.Response.ID != "" {
		s.responseID = event.Response.ID
	}
}

// sinceLastEvent is the silence before now, measured from the start of reading
// when no event has arrived.
func (s responsesStreamStats) sinceLastEvent(now time.Time) time.Duration {
	if !s.lastEventAt.IsZero() {
		return now.Sub(s.lastEventAt)
	}
	if !s.startedAt.IsZero() {
		return now.Sub(s.startedAt)
	}
	return 0
}

// logFields describes the stream at now for diagnostics.
func (s responsesStreamStats) logFields(now time.Time) logrus.Fields {
	lastEvent := s.lastEventType
	if lastEvent == "" {
		lastEvent = "none"
	}
	fields := logrus.Fields{
		"events":           s.events,
		"last_event":       lastEvent,
		"since_last_event": s.sinceLastEvent(now).Round(time.Millisecond).String(),
		"max_event_gap":    s.maxGap.Round(time.Millisecond).String(),
	}
	if !s.startedAt.IsZero() {
		fields["stream_duration"] = now.Sub(s.startedAt).Round(time.Millisecond).String()
	}
	if s.responseID != "" {
		fields["response_id"] = s.responseID
	}
	return fields
}

// logResponsesStreamOutcome reports how a stream attempt ended. Failures and
// cancellations include the last event and the silence since, which separates
// a request that never started from one that stalled partway through.
func logResponsesStreamOutcome(
	ctx context.Context,
	kind responsesRequestKind,
	transportName string,
	connectionGeneration uint64,
	stats responsesStreamStats,
	err error,
) {
	now := time.Now()
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("kodelet.stream.events", stats.events),
		attribute.Int64("kodelet.stream.max_event_gap_ms", stats.maxGap.Milliseconds()),
	)
	entry := logger.G(ctx).
		WithFields(stats.logFields(now)).
		WithField("request_kind", string(kind)).
		WithField("transport", transportName)
	if connectionGeneration != 0 {
		entry = entry.WithField("connection_generation", connectionGeneration)
	}

	switch {
	case err == nil:
		entry.Debug("Responses stream completed")
	case errors.Is(err, context.Canceled):
		entry.Info("Responses stream cancelled")
	default:
		entry.WithError(err).Warn("Responses stream failed")
	}
}
