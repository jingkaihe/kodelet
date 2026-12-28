package extension

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// ErrConversationQueryUnavailable reports a host that cannot answer
// QueryConversations. Only the daemon can, for its own extensions.
var ErrConversationQueryUnavailable = errors.New("conversation queries are available only to daemon extensions")

// QueryConversationsOptions configures QueryConversations.
type QueryConversationsOptions struct {
	// MaxRows is the maximum number of rows, 1-1000; 0 uses 100.
	MaxRows int
	// MaxCellChars caps each text value, 1-100000; 0 uses 4000.
	MaxCellChars int
}

// ConversationQueryResult holds a query's columns and rows. Values decode as
// float64, string, or nil; integers beyond ±(2^53-1) arrive as decimal
// strings, and text cut at MaxCellChars ends with "… [+N chars]".
type ConversationQueryResult struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
	// Truncated reports that the query produced more rows than were returned.
	Truncated bool `json:"truncated"`
	// TruncatedCells counts text values cut at MaxCellChars.
	TruncatedCells int `json:"truncatedCells"`
	// IndexPending counts conversations not yet in the event log; results
	// may be incomplete while it is nonzero.
	IndexPending int   `json:"indexPending"`
	ElapsedMs    int64 `json:"elapsedMs"`
}

// CanQueryConversations reports whether QueryConversations is available.
func (t *ToolContext) CanQueryConversations() bool {
	return capabilityTrue(t.env.capabilities(), "conversations", "query")
}

// QueryConversations runs one read-only SQL statement (SELECT, WITH, or VALUES)
// on the event log of saved conversations, during this tool call. A statement
// that Kodelet rejects returns an *RPCError whose Message explains why.
func (t *ToolContext) QueryConversations(ctx context.Context, sql string, opts QueryConversationsOptions) (ConversationQueryResult, error) {
	if !t.CanQueryConversations() {
		return ConversationQueryResult{}, ErrConversationQueryUnavailable
	}
	params := map[string]any{"sql": strings.TrimSpace(sql)}
	if opts.MaxRows != 0 {
		params["maxRows"] = opts.MaxRows
	}
	if opts.MaxCellChars != 0 {
		params["maxCellChars"] = opts.MaxCellChars
	}
	raw, err := t.env.client.request(ctx, "kodelet.conversations.query", params)
	if err != nil {
		return ConversationQueryResult{}, err
	}
	var result ConversationQueryResult
	if err := json.Unmarshal(raw, &result); err != nil || result.Columns == nil || result.Rows == nil {
		return ConversationQueryResult{}, errors.New("invalid conversation query response from Kodelet host")
	}
	return result, nil
}
