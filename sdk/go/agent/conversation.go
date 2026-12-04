package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	conversationStatusMethod = "_conversation/status"
	conversationStopMethod   = "_conversation/stop"
	conversationSearchMethod = "_conversation/search"
	conversationGetMethod    = "_conversation/get"
	conversationQueryMethod  = "_conversation/query"
	// codeResourceNotFound is ACP's error code for a missing resource.
	codeResourceNotFound = -32002
)

var (
	// ErrConversationNotFound reports that the daemon has neither the
	// conversation nor any turn submitted to it.
	ErrConversationNotFound = errors.New("conversation not found")
	// ErrConversationsUnsupported reports that kodelet acp predates the
	// conversation methods (conversations version 1).
	ErrConversationsUnsupported = errors.New("kodelet acp does not support conversation methods (conversations version 1); update Kodelet and the daemon")
	// ErrConversationQueryUnsupported reports that kodelet acp predates
	// QueryConversations (_meta.conversations.query).
	ErrConversationQueryUnsupported = errors.New("kodelet acp does not support conversation queries (_meta.conversations.query); update Kodelet and the daemon")
)

// Turn statuses reported by ConversationTurn.Status.
const (
	TurnAccepted    = "accepted"
	TurnRunning     = "running"
	TurnSucceeded   = "succeeded"
	TurnFailed      = "failed"
	TurnCancelled   = "cancelled"
	TurnInterrupted = "interrupted"
)

// ConversationStatus is a conversation's state without its messages, cheap
// enough to poll. A conversation whose first turn was accepted but not yet
// saved has only ID, Running, and LatestTurn.
type ConversationStatus struct {
	ID       string `json:"id"`
	CWD      string `json:"cwd,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Model    string `json:"model,omitempty"`
	RunnerID string `json:"runnerId,omitempty"`
	Summary  string `json:"summary,omitempty"`
	// Running is true while the daemon is running or about to run a turn.
	Running      bool              `json:"running"`
	MessageCount int               `json:"messageCount"`
	CreatedAt    *time.Time        `json:"createdAt,omitempty"`
	UpdatedAt    *time.Time        `json:"updatedAt,omitempty"`
	Usage        ConversationUsage `json:"usage"`
	// LatestTurn is the most recently submitted turn, or nil if the
	// conversation has none on record.
	LatestTurn *ConversationTurn `json:"latestTurn,omitempty"`
}

// ConversationUsage is a conversation's token usage and estimated cost.
type ConversationUsage struct {
	InputTokens          int     `json:"inputTokens"`
	OutputTokens         int     `json:"outputTokens"`
	CacheReadTokens      int     `json:"cacheReadTokens"`
	CacheWriteTokens     int     `json:"cacheWriteTokens"`
	InputCost            float64 `json:"inputCost"`
	OutputCost           float64 `json:"outputCost"`
	CacheReadCost        float64 `json:"cacheReadCost"`
	CacheWriteCost       float64 `json:"cacheWriteCost"`
	TotalCost            float64 `json:"totalCost"`
	CurrentContextWindow int     `json:"currentContextWindow"`
	MaxContextWindow     int     `json:"maxContextWindow"`
}

// ConversationTurn is the daemon's record of one submitted turn.
type ConversationTurn struct {
	ID string `json:"id"`
	// Status is one of the Turn* constants.
	Status string `json:"status"`
	// Result is the final reply of a succeeded turn.
	Result    string    `json:"result,omitempty"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Terminal reports whether the turn has finished.
func (t ConversationTurn) Terminal() bool {
	return t.Status != TurnAccepted && t.Status != TurnRunning
}

// StopConversationOptions configures StopConversation.
type StopConversationOptions struct {
	// TurnID stops only that turn, including one the daemon has accepted
	// but not started. Empty stops whatever turn is running.
	TurnID string
}

// SearchConversationsOptions configures SearchConversations.
type SearchConversationsOptions struct {
	// CWD keeps only conversations saved with this exact absolute directory.
	CWD string
	// RunnerID keeps only conversations on this runner.
	RunnerID string
	// Limit is the maximum number of conversations, 1-100; 0 uses 10.
	Limit int
	// Offset skips that many of the most relevant conversations.
	Offset int
	// Matches is the number of highlighted excerpts per conversation, 1-10;
	// 0 uses 3.
	Matches int
}

// ConversationSearchResults is one page of matching conversations, most
// relevant first.
type ConversationSearchResults struct {
	Conversations []ConversationSearchResult `json:"conversations"`
	// Total counts every matching conversation, not only this page.
	Total int `json:"total"`
	// SearchPending counts conversations not yet indexed; results may be
	// incomplete while it is nonzero.
	SearchPending int `json:"searchPending"`
}

// ConversationSearchResult is one matching conversation.
type ConversationSearchResult struct {
	ID           string                    `json:"id"`
	Title        string                    `json:"title"`
	CWD          string                    `json:"cwd,omitempty"`
	RunnerID     string                    `json:"runnerId,omitempty"`
	CreatedAt    time.Time                 `json:"createdAt"`
	UpdatedAt    time.Time                 `json:"updatedAt"`
	MessageCount int                       `json:"messageCount"`
	MatchCount   int                       `json:"matchCount"`
	Matches      []ConversationSearchMatch `json:"matches"`
}

// ConversationSearchMatch is a highlighted excerpt; matched terms are wrapped
// in "**".
type ConversationSearchMatch struct {
	// EntryIndex is the entry's position in the transcript; the title uses -1.
	EntryIndex int    `json:"entryIndex"`
	Role       string `json:"role,omitempty"`
	// Kind is title, text, tool-use, or compaction.
	Kind    string `json:"kind"`
	Snippet string `json:"snippet"`
}

// ConversationFormat selects the transcript GetConversation returns.
type ConversationFormat string

const (
	// ConversationMarkdown renders the transcript, including tool calls and
	// results, after a metadata header, like kodelet conversation show
	// --format markdown.
	ConversationMarkdown ConversationFormat = "markdown"
	// ConversationMessages lists display messages as role and content.
	ConversationMessages ConversationFormat = "messages"
)

// GetConversationOptions configures GetConversation.
type GetConversationOptions struct {
	// Format defaults to ConversationMarkdown.
	Format ConversationFormat
	// TruncateToolResults shortens verbose tool results in Markdown.
	TruncateToolResults bool
}

// Conversation is a saved conversation's metadata and transcript. Markdown is
// set for ConversationMarkdown and Messages for ConversationMessages.
type Conversation struct {
	ID        string                `json:"id"`
	Title     string                `json:"title"`
	CWD       string                `json:"cwd,omitempty"`
	RunnerID  string                `json:"runnerId,omitempty"`
	CreatedAt time.Time             `json:"createdAt"`
	UpdatedAt time.Time             `json:"updatedAt"`
	Markdown  string                `json:"markdown,omitempty"`
	Messages  []ConversationMessage `json:"messages,omitempty"`
}

// ConversationMessage is one display message of a saved conversation.
type ConversationMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// QueryConversationsOptions configures QueryConversations.
type QueryConversationsOptions struct {
	// MaxRows is the maximum number of rows, 1-1000; 0 uses 100.
	MaxRows int
	// MaxCellChars caps each text value, 1-100000; 0 uses 4000.
	MaxCellChars int
}

// ConversationQueryResult holds a query's columns and rows. Values decode as
// int64 for integers, float64 for other numbers, string, or nil; text cut at
// MaxCellChars ends with "… [+N chars]".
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

// UnmarshalJSON decodes integer values as int64, because float64 holds
// integers exactly only up to 2^53.
func (r *ConversationQueryResult) UnmarshalJSON(data []byte) error {
	type plain ConversationQueryResult
	var decoded plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	for _, row := range decoded.Rows {
		for i, value := range row {
			if number, ok := value.(json.Number); ok {
				row[i] = queryNumber(number)
			}
		}
	}
	*r = ConversationQueryResult(decoded)
	return nil
}

func queryNumber(number json.Number) any {
	if value, err := number.Int64(); err == nil {
		return value
	}
	if value, err := number.Float64(); err == nil {
		return value
	}
	return number.String()
}

// QueryConversations runs one read-only SQL statement (SELECT, WITH, or
// VALUES) against the daemon's conversation event log through a short-lived
// kodelet acp process. The log has the tables conversations, events, and
// events_fts (FTS5 over events.content); see kodelet conversation query
// --help. A query the daemon rejects, such as a syntax error, returns an
// *RPCError whose Message explains why.
func (c *Client) QueryConversations(ctx context.Context, sql string, opts QueryConversationsOptions) (ConversationQueryResult, error) {
	sql = strings.TrimSpace(sql)
	if sql == "" {
		return ConversationQueryResult{}, errors.New("sql is required")
	}
	params := map[string]any{"sql": sql}
	if opts.MaxRows != 0 {
		params["maxRows"] = opts.MaxRows
	}
	if opts.MaxCellChars != 0 {
		params["maxCellChars"] = opts.MaxCellChars
	}
	raw, err := c.conversationRequest(ctx, conversationQueryMethod, params)
	if err != nil {
		return ConversationQueryResult{}, err
	}
	var result ConversationQueryResult
	if err := json.Unmarshal(raw, &result); err != nil || result.Columns == nil || result.Rows == nil {
		return ConversationQueryResult{}, errors.New("invalid _conversation/query response from kodelet acp")
	}
	return result, nil
}

// SearchConversations searches saved conversations by full text, most
// relevant first, through a short-lived kodelet acp process. Bare words match
// as prefixes and "quoted text" as an exact phrase; all terms must appear in
// the same message.
func (c *Client) SearchConversations(ctx context.Context, query string, opts SearchConversationsOptions) (ConversationSearchResults, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return ConversationSearchResults{}, errors.New("search query is required")
	}
	params := map[string]any{"query": query}
	for key, value := range map[string]string{"cwd": opts.CWD, "runnerId": opts.RunnerID} {
		if value = strings.TrimSpace(value); value != "" {
			params[key] = value
		}
	}
	for key, value := range map[string]int{"limit": opts.Limit, "offset": opts.Offset, "matches": opts.Matches} {
		if value != 0 {
			params[key] = value
		}
	}
	raw, err := c.conversationRequest(ctx, conversationSearchMethod, params)
	if err != nil {
		return ConversationSearchResults{}, err
	}
	var results ConversationSearchResults
	if err := json.Unmarshal(raw, &results); err != nil || results.Conversations == nil {
		return ConversationSearchResults{}, errors.New("invalid _conversation/search response from kodelet acp")
	}
	return results, nil
}

// GetConversation reads a saved conversation's transcript through a
// short-lived kodelet acp process. It returns an error wrapping
// ErrConversationNotFound for an unknown conversation.
func (c *Client) GetConversation(ctx context.Context, conversationID string, opts GetConversationOptions) (Conversation, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return Conversation{}, errors.New("conversation ID is required")
	}
	format := opts.Format
	if format == "" {
		format = ConversationMarkdown
	}
	if format != ConversationMarkdown && format != ConversationMessages {
		return Conversation{}, fmt.Errorf("conversation format must be %s or %s", ConversationMarkdown, ConversationMessages)
	}
	params := map[string]any{"conversationId": conversationID, "format": string(format)}
	if opts.TruncateToolResults {
		params["truncateToolResults"] = true
	}
	raw, err := c.conversationRequest(ctx, conversationGetMethod, params)
	if err != nil {
		return Conversation{}, conversationError(conversationID, err)
	}
	var conversation Conversation
	err = json.Unmarshal(raw, &conversation)
	hasTranscript := conversation.Markdown != ""
	if format == ConversationMessages {
		hasTranscript = conversation.Messages != nil
	}
	if err != nil || conversation.ID != conversationID || !hasTranscript {
		return Conversation{}, errors.New("invalid _conversation/get response from kodelet acp")
	}
	return conversation, nil
}

// GetConversationStatus reads a conversation's status from the daemon
// without loading its messages. It starts a short-lived kodelet acp process
// and returns an error wrapping ErrConversationNotFound for an unknown
// conversation.
func (c *Client) GetConversationStatus(ctx context.Context, conversationID string) (ConversationStatus, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return ConversationStatus{}, errors.New("conversation ID is required")
	}
	raw, err := c.conversationRequest(ctx, conversationStatusMethod, map[string]any{"conversationId": conversationID})
	if err != nil {
		return ConversationStatus{}, conversationError(conversationID, err)
	}
	var status ConversationStatus
	if err := json.Unmarshal(raw, &status); err != nil || status.ID != conversationID {
		return ConversationStatus{}, errors.New("invalid _conversation/status response from kodelet acp")
	}
	return status, nil
}

// StopConversation asks the daemon to stop a conversation's running turn. It
// returns once the stop is accepted; poll GetConversationStatus for the
// turn's final status.
func (c *Client) StopConversation(ctx context.Context, conversationID string, opts StopConversationOptions) error {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return errors.New("conversation ID is required")
	}
	params := map[string]any{"conversationId": conversationID}
	if turnID := strings.TrimSpace(opts.TurnID); turnID != "" {
		params["turnId"] = turnID
	}
	_, err := c.conversationRequest(ctx, conversationStopMethod, params)
	return conversationError(conversationID, err)
}

// conversationRequest sends one conversation request through a kodelet acp
// process that lives only for the call.
func (c *Client) conversationRequest(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	args := []string{"acp"}
	if c.opts.Server != "" {
		args = append(args, "--server", c.opts.Server)
	}
	proc, err := c.start(c.opts.Command, args, c.env())
	if err != nil {
		return nil, err
	}
	conn := newACPConn(proc, nil, nil)
	raw, err := conversationCall(ctx, conn, method, params)
	if closeErr := conn.close(); closeErr != nil && err == nil {
		err = closeErr
	}
	return raw, err
}

func conversationCall(ctx context.Context, conn *acpConn, method string, params map[string]any) (json.RawMessage, error) {
	if err := conn.initialize(ctx); err != nil {
		return nil, err
	}
	conn.mu.Lock()
	supported, querySupported := conn.conversations, conn.conversationQuery
	conn.mu.Unlock()
	if !supported {
		return nil, ErrConversationsUnsupported
	}
	if method == conversationQueryMethod && !querySupported {
		return nil, ErrConversationQueryUnsupported
	}
	return conn.request(ctx, method, params)
}

func conversationError(conversationID string, err error) error {
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == codeResourceNotFound {
		return fmt.Errorf("%w: %s", ErrConversationNotFound, conversationID)
	}
	return err
}
