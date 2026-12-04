package conversations

import "time"

// Event kinds in the conversation event log.
const (
	EventKindText       = "text"
	EventKindThinking   = "thinking"
	EventKindToolUse    = "tool-use"
	EventKindToolResult = "tool-result"
	EventKindCompaction = "compaction"
	EventKindNotice     = "notice"
)

// Event query limits shared by the daemon, its clients, and the CLI.
const (
	DefaultEventQueryRows      = 100
	MaxEventQueryRows          = 1000
	DefaultEventQueryCellChars = 4000
	MaxEventQueryCellChars     = 100_000
)

// ConversationVersion identifies one saved revision of a conversation. Moving
// a conversation changes its directory and runner but keeps UpdatedAt, so
// indexes compare all three.
type ConversationVersion struct {
	ID        string    `db:"id"`
	UpdatedAt time.Time `db:"updated_at"`
	CWD       string    `db:"cwd"`
	RunnerID  string    `db:"runner_id"`
}

// EventQueryRequest runs one read-only SQL statement against the
// conversation event log.
type EventQueryRequest struct {
	SQL string `json:"sql"`
	// MaxRows is 1-1000; 0 uses 100.
	MaxRows int `json:"maxRows,omitempty"`
	// MaxCellChars caps each text value, 1-100000; 0 uses 4000.
	MaxCellChars int `json:"maxCellChars,omitempty"`
}

// EventQueryResponse holds a query's columns and rows. Values are JSON
// numbers, strings, or null; truncated text ends with "… [+N chars]".
// Integers beyond ±(2^53-1) are decimal strings, so clients that read
// numbers as doubles keep them exact.
type EventQueryResponse struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
	// Truncated reports that the query produced more rows than were returned.
	Truncated bool `json:"truncated"`
	// TruncatedCells counts text values cut at MaxCellChars.
	TruncatedCells int `json:"truncatedCells"`
	// IndexPending counts conversations not yet projected into the event
	// log; results may be incomplete while it is nonzero.
	IndexPending int   `json:"indexPending"`
	ElapsedMs    int64 `json:"elapsedMs"`
}
