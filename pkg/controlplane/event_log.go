package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/pkg/conversations/eventlog"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/logger"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

// maxEventQueryBodyBytes bounds a query request body: the SQL plus options.
const maxEventQueryBodyBytes = eventlog.MaxQueryBytes + 4096

// openEventLog opens the conversation event log beside the main database.
// The event log is a rebuildable cache, so a failure disables event queries
// rather than the server.
func openEventLog(ctx context.Context, database *db.DB, conversationStore any) (*db.DB, *eventlog.Indexer) {
	source, ok := conversationStore.(eventlog.Source)
	if !ok {
		return nil, nil
	}
	path := filepath.Join(filepath.Dir(database.Path()), eventlog.FileName)
	eventDatabase, err := db.Open(ctx, path)
	if err != nil {
		logger.G(ctx).WithError(err).WithField("path", path).
			Warn("failed to open the conversation event log; conversation queries are unavailable")
		return nil, nil
	}
	store, err := eventlog.NewStore(ctx, eventDatabase)
	if err != nil {
		_ = eventDatabase.Close()
		logger.G(ctx).WithError(err).WithField("path", path).
			Warn("failed to prepare the conversation event log; conversation queries are unavailable")
		return nil, nil
	}
	return eventDatabase, eventlog.NewIndexer(store, source)
}

func (s *Server) startEventIndexer() {
	if s.eventIndexer == nil || s.eventIndexDone != nil || s.runCtx == nil {
		return
	}
	done := make(chan struct{})
	s.eventIndexDone = done
	go func() {
		defer close(done)
		s.eventIndexer.Run(s.runCtx)
	}()
}

// waitForEventIndexer lets an in-flight projection write finish before the
// databases close. Stop cancels the run context the loop uses.
func (s *Server) waitForEventIndexer() {
	if s.eventIndexDone == nil {
		return
	}
	select {
	case <-s.eventIndexDone:
	case <-time.After(s.httpShutdownTimeout()):
		logger.G(s.runCtx).Warn("the conversation event indexer did not stop before the shutdown timeout")
	}
}

// handleQueryConversationEvents runs one read-only SQL statement against the
// conversation event log after a budgeted catch-up of recent saves.
func (s *Server) handleQueryConversationEvents(w http.ResponseWriter, r *http.Request) {
	if s.eventIndexer == nil {
		s.writeErrorResponse(w, http.StatusServiceUnavailable, "the conversation event log is unavailable on this server", nil)
		return
	}
	var request convtypes.EventQueryRequest
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventQueryBodyBytes))
	if err != nil {
		s.writeErrorResponse(w, http.StatusRequestEntityTooLarge, "the query request is too large", nil)
		return
	}
	if err := json.Unmarshal(body, &request); err != nil {
		s.writeErrorResponse(w, http.StatusBadRequest, "invalid query request body", nil)
		return
	}
	response, err := s.queryConversationEvents(r.Context(), request)
	if errors.Is(err, eventlog.ErrInvalidQuery) {
		s.writeErrorResponse(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if err != nil {
		s.writeErrorResponse(w, http.StatusInternalServerError, "failed to query the conversation event log", err)
		return
	}
	s.writeJSONResponse(w, response)
}

func (s *Server) queryConversationEvents(ctx context.Context, request convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
	if s.eventIndexer == nil {
		return convtypes.EventQueryResponse{}, errors.New("the conversation event log is unavailable on this server")
	}
	pending, err := s.eventIndexer.Refresh(ctx)
	if err != nil && ctx.Err() == nil {
		logger.G(ctx).WithError(err).Warn("failed to refresh the conversation event log before a query")
	}
	response, err := s.eventIndexer.Store().Query(ctx, request)
	response.IndexPending = pending
	return response, err
}
