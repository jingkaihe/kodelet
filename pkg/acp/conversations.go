package acp

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jingkaihe/kodelet/pkg/acp/acptypes"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/llm"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/pkg/errors"
)

const (
	defaultConversationSearchLimit   = 10
	maxConversationSearchLimit       = 100
	defaultConversationSearchMatches = 3
)

// handleConversationStatus answers _conversation/status from the server
// without opening a session.
func (s *Server) handleConversationStatus(req *acptypes.Request) error {
	var params acptypes.ConversationStatusRequest
	client, ok, err := s.conversationRequest(req, &params, func() error {
		return normalizeConversationID(&params.ConversationID)
	})
	if !ok {
		return err
	}
	status, err := client.GetConversationStatus(s.clientCtx, params.ConversationID)
	if err != nil {
		return s.sendConversationError(req, err)
	}
	return s.sendResult(req.ID, status)
}

// handleConversationStop answers _conversation/stop. It returns once the
// server has accepted the stop; poll _conversation/status for the outcome.
func (s *Server) handleConversationStop(req *acptypes.Request) error {
	var params acptypes.ConversationStopRequest
	client, ok, err := s.conversationRequest(req, &params, func() error {
		return normalizeConversationID(&params.ConversationID)
	})
	if !ok {
		return err
	}
	if err := client.StopConversationTurn(s.clientCtx, params.ConversationID, strings.TrimSpace(params.TurnID)); err != nil {
		return s.sendConversationError(req, err)
	}
	return s.sendResult(req.ID, struct{}{})
}

// handleConversationSearch answers _conversation/search with saved
// conversations ranked by relevance.
func (s *Server) handleConversationSearch(req *acptypes.Request) error {
	var params acptypes.ConversationSearchRequest
	client, ok, err := s.conversationRequest(req, &params, func() error {
		return normalizeConversationSearch(&params)
	})
	if !ok {
		return err
	}
	result, err := client.QueryConversations(s.clientCtx, conversations.ListConversationsRequest{
		SearchTerm:    params.Query,
		SearchMatches: params.Matches,
		CWD:           params.CWD,
		RunnerID:      params.RunnerID,
		Limit:         params.Limit,
		Offset:        params.Offset,
		SortBy:        "relevance",
		SortOrder:     "desc",
	})
	if err != nil {
		return s.sendConversationError(req, err)
	}
	response := acptypes.ConversationSearchResponse{
		Conversations: make([]acptypes.ConversationSearchResult, 0, len(result.Conversations)),
		Total:         result.Total,
		SearchPending: result.SearchPending,
	}
	for _, summary := range result.Conversations {
		found := acptypes.ConversationSearchResult{
			ID:           summary.ID,
			Title:        conversations.ConversationTitle(summary.Metadata, summary.Summary, summary.FirstMessage),
			CWD:          summary.CWD,
			RunnerID:     conversationRunnerID(summary.Metadata),
			CreatedAt:    summary.CreatedAt,
			UpdatedAt:    summary.UpdatedAt,
			MessageCount: summary.MessageCount,
			Matches:      []acptypes.ConversationSearchMatch{},
		}
		if summary.Search != nil {
			found.MatchCount = summary.Search.MatchCount
			for _, match := range summary.Search.Matches {
				found.Matches = append(found.Matches, acptypes.ConversationSearchMatch(match))
			}
		}
		response.Conversations = append(response.Conversations, found)
	}
	return s.sendResult(req.ID, response)
}

// handleConversationGet answers _conversation/get with a saved conversation's
// transcript, rendered here so every SDK shares one renderer.
func (s *Server) handleConversationGet(req *acptypes.Request) error {
	var params acptypes.ConversationGetRequest
	client, ok, err := s.conversationRequest(req, &params, func() error {
		if err := normalizeConversationID(&params.ConversationID); err != nil {
			return err
		}
		switch params.Format {
		case "":
			params.Format = acptypes.ConversationFormatMarkdown
		case acptypes.ConversationFormatMarkdown, acptypes.ConversationFormatMessages:
		default:
			return errors.Errorf("format must be %s or %s", acptypes.ConversationFormatMarkdown, acptypes.ConversationFormatMessages)
		}
		return nil
	})
	if !ok {
		return err
	}
	record, err := client.LoadConversationRecord(s.clientCtx, params.ConversationID)
	var httpErr *chat.ControlPlaneHTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
		err = errors.Wrapf(convtypes.ErrConversationNotFound, "%s", params.ConversationID)
	}
	if err != nil {
		return s.sendConversationError(req, err)
	}
	response := acptypes.ConversationGetResponse{
		ID:        record.ID,
		Title:     conversations.ConversationTitle(record.Metadata, record.Summary),
		CWD:       record.CWD,
		RunnerID:  conversationRunnerID(record.Metadata),
		CreatedAt: record.CreatedAt,
		UpdatedAt: record.UpdatedAt,
	}
	if params.Format == acptypes.ConversationFormatMessages {
		messages, err := llm.ExtractConversationRecordMessages(record)
		if err != nil {
			return s.sendError(req.ID, acptypes.ErrCodeInternalError, "failed to read conversation messages: "+err.Error(), nil)
		}
		response.Messages = make([]acptypes.ConversationMessage, 0, len(messages))
		for _, message := range messages {
			response.Messages = append(response.Messages, acptypes.ConversationMessage(message))
		}
		return s.sendResult(req.ID, response)
	}
	body, err := llm.RenderConversationRecordMarkdown(record, llm.ConversationMarkdownOptions{
		TruncateToolResults: params.TruncateToolResults,
	})
	if err != nil {
		return s.sendError(req.ID, acptypes.ErrCodeInternalError, "failed to render conversation markdown: "+err.Error(), nil)
	}
	response.Markdown = conversations.RenderHeaderMarkdown(record) + "\n" + body
	return s.sendResult(req.ID, response)
}

// handleConversationQuery answers _conversation/query by running one
// read-only SQL statement against the daemon's conversation event log.
// Queries the daemon rejects, such as syntax errors, are invalid params whose
// message the caller can act on.
func (s *Server) handleConversationQuery(req *acptypes.Request) error {
	var params acptypes.ConversationQueryRequest
	client, ok, err := s.conversationRequest(req, &params, func() error {
		params.SQL = strings.TrimSpace(params.SQL)
		switch {
		case params.SQL == "":
			return errors.New("sql is required")
		case params.MaxRows < 0 || params.MaxRows > convtypes.MaxEventQueryRows:
			return errors.Errorf("maxRows must be between 1 and %d", convtypes.MaxEventQueryRows)
		case params.MaxCellChars < 0 || params.MaxCellChars > convtypes.MaxEventQueryCellChars:
			return errors.Errorf("maxCellChars must be between 1 and %d", convtypes.MaxEventQueryCellChars)
		}
		return nil
	})
	if !ok {
		return err
	}
	result, err := client.QueryConversationEvents(s.clientCtx, convtypes.EventQueryRequest{
		SQL:          params.SQL,
		MaxRows:      params.MaxRows,
		MaxCellChars: params.MaxCellChars,
	})
	var httpErr *chat.ControlPlaneHTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusBadRequest && httpErr.Message != "" {
		return s.sendError(req.ID, acptypes.ErrCodeInvalidParams, httpErr.Message, nil)
	}
	if err != nil {
		return s.sendConversationError(req, err)
	}
	if result.Rows == nil {
		result.Rows = [][]any{}
	}
	if result.Columns == nil {
		result.Columns = []string{}
	}
	return s.sendResult(req.ID, acptypes.ConversationQueryResponse(result))
}

// conversationRequest decodes and validates a conversation method's params and
// returns the server client. When ok is false the error response has been
// sent and err is the result of sending it.
func (s *Server) conversationRequest(req *acptypes.Request, params any, validate func() error) (client RemoteChatClient, ok bool, err error) {
	if s.remoteSessions == nil {
		return nil, false, s.sendError(req.ID, acptypes.ErrCodeMethodNotFound, "Method not found", nil)
	}
	if !s.initialized.Load() {
		return nil, false, s.sendError(req.ID, acptypes.ErrCodeInternalError, "Not initialized", nil)
	}
	if err := json.Unmarshal(req.Params, params); err != nil {
		return nil, false, s.sendError(req.ID, acptypes.ErrCodeInvalidParams, "Invalid params", err.Error())
	}
	if err := validate(); err != nil {
		return nil, false, s.sendError(req.ID, acptypes.ErrCodeInvalidParams, err.Error(), nil)
	}
	client, _, err = s.remoteSessions.waitForClient(s.clientCtx)
	if err != nil {
		return nil, false, s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
	}
	return client, true, nil
}

func normalizeConversationID(conversationID *string) error {
	*conversationID = strings.TrimSpace(*conversationID)
	if *conversationID == "" {
		return errors.New("conversation ID is required")
	}
	return nil
}

func normalizeConversationSearch(params *acptypes.ConversationSearchRequest) error {
	params.Query = strings.TrimSpace(params.Query)
	params.CWD = strings.TrimSpace(params.CWD)
	params.RunnerID = strings.TrimSpace(params.RunnerID)
	switch {
	case params.Query == "":
		return errors.New("search query is required")
	case params.Limit < 0 || params.Limit > maxConversationSearchLimit:
		return errors.Errorf("limit must be between 1 and %d", maxConversationSearchLimit)
	case params.Offset < 0:
		return errors.New("offset must not be negative")
	case params.Matches < 0 || params.Matches > convtypes.MaxSearchMatches:
		return errors.Errorf("matches must be between 1 and %d", convtypes.MaxSearchMatches)
	}
	if params.Limit == 0 {
		params.Limit = defaultConversationSearchLimit
	}
	if params.Matches == 0 {
		params.Matches = defaultConversationSearchMatches
	}
	return nil
}

func conversationRunnerID(metadata map[string]any) string {
	runnerID, _ := metadata[convtypes.RunnerIDMetadataKey].(string)
	return strings.TrimSpace(runnerID)
}

func (s *Server) sendConversationError(req *acptypes.Request, err error) error {
	if errors.Is(err, convtypes.ErrConversationNotFound) {
		return s.sendError(req.ID, acptypes.ErrCodeResourceNotFound, "conversation not found", nil)
	}
	return s.sendError(req.ID, acptypes.ErrCodeInternalError, err.Error(), nil)
}
