package eventlog

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pkg/errors"

	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

const (
	// QueryTimeout bounds one query, including waiting for a query slot.
	QueryTimeout = 10 * time.Second
	// MaxQueryBytes bounds the SQL text.
	MaxQueryBytes = 32 * 1024
	// maxResponseBytes bounds the JSON encoding of a result's columns and
	// rows; rows past it are dropped and the result is marked truncated. It
	// leaves room for the other fields and for callers that wrap the result
	// under a 1 MiB limit, such as the memory extension's structured content.
	maxResponseBytes = 1<<20 - 16<<10
	// maxExactInteger is the largest integer a double holds exactly. JSON
	// clients such as JavaScript read every number as a double, so larger
	// integers are sent as decimal strings.
	maxExactInteger = 1<<53 - 1
)

// ErrInvalidQuery matches every QueryError.
var ErrInvalidQuery = stderrors.New("invalid event log query")

// QueryError reports a query rejected because of the query itself, such as
// a write, a syntax error, or the time limit. Its message is meant for the
// agent that wrote the query.
type QueryError struct {
	Message string
}

func (e *QueryError) Error() string {
	return e.Message
}

// Is makes errors.Is(err, ErrInvalidQuery) match.
func (e *QueryError) Is(target error) bool {
	return target == ErrInvalidQuery
}

func invalidQuery(format string, args ...any) error {
	return &QueryError{Message: fmt.Sprintf(format, args...)}
}

// Query runs one read-only SELECT, WITH, or VALUES statement.
func (s *Store) Query(ctx context.Context, request convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
	start := time.Now()
	statement, err := ValidateQuery(request.SQL)
	if err != nil {
		return convtypes.EventQueryResponse{}, err
	}
	maxRows, maxCellChars, err := queryLimits(request)
	if err != nil {
		return convtypes.EventQueryResponse{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, s.queryTimeout)
	defer cancel()
	select {
	case s.queries <- struct{}{}:
		defer func() { <-s.queries }()
	case <-ctx.Done():
		return convtypes.EventQueryResponse{}, s.queryContextError(ctx, ctx.Err())
	}

	conn, err := s.db.Reader.Conn(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return convtypes.EventQueryResponse{}, s.queryContextError(ctx, err)
		}
		return convtypes.EventQueryResponse{}, errors.Wrap(err, "failed to open an event log connection")
	}
	defer conn.Close()
	stopInterrupt, err := interruptWhenDone(ctx, conn)
	if err != nil {
		return convtypes.EventQueryResponse{}, err
	}
	defer stopInterrupt()

	rows, err := conn.QueryContext(ctx, statement)
	if err != nil {
		return convtypes.EventQueryResponse{}, s.queryContextError(ctx, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return convtypes.EventQueryResponse{}, errors.Wrap(err, "failed to read query columns")
	}
	response := convtypes.EventQueryResponse{Columns: columns, Rows: [][]any{}}
	encodedColumns, err := json.Marshal(columns)
	if err != nil {
		return convtypes.EventQueryResponse{}, errors.Wrap(err, "failed to encode query columns")
	}
	size := len(encodedColumns)
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rows.Next() {
		if len(response.Rows) == maxRows {
			response.Truncated = true
			break
		}
		if err := rows.Scan(pointers...); err != nil {
			return convtypes.EventQueryResponse{}, s.queryContextError(ctx, err)
		}
		row := make([]any, len(values))
		truncatedCells := 0
		for i, value := range values {
			var truncated bool
			row[i], truncated = jsonValue(value, maxCellChars)
			if truncated {
				truncatedCells++
			}
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return convtypes.EventQueryResponse{}, errors.Wrap(err, "failed to encode a query row")
		}
		size += len(encoded) + 1
		if size > maxResponseBytes {
			if len(response.Rows) == 0 {
				return convtypes.EventQueryResponse{}, invalidQuery("the first row is larger than the %d KiB result limit; select fewer or shorter columns, such as substr(content, 1, 2000)", maxResponseBytes>>10)
			}
			response.Truncated = true
			break
		}
		response.Rows = append(response.Rows, row)
		response.TruncatedCells += truncatedCells
	}
	if err := rows.Err(); err != nil {
		return convtypes.EventQueryResponse{}, s.queryContextError(ctx, err)
	}
	response.ElapsedMs = time.Since(start).Milliseconds()
	return response, nil
}

func queryLimits(request convtypes.EventQueryRequest) (int, int, error) {
	maxRows := request.MaxRows
	if maxRows == 0 {
		maxRows = convtypes.DefaultEventQueryRows
	}
	if maxRows < 1 || maxRows > convtypes.MaxEventQueryRows {
		return 0, 0, invalidQuery("maxRows must be between 1 and %d", convtypes.MaxEventQueryRows)
	}
	maxCellChars := request.MaxCellChars
	if maxCellChars == 0 {
		maxCellChars = convtypes.DefaultEventQueryCellChars
	}
	if maxCellChars < 1 || maxCellChars > convtypes.MaxEventQueryCellChars {
		return 0, 0, invalidQuery("maxCellChars must be between 1 and %d", convtypes.MaxEventQueryCellChars)
	}
	return maxRows, maxCellChars, nil
}

// queryContextError reports the time limit or a SQLite error as an invalid
// query, so callers can show the message to the agent that wrote it.
func (s *Store) queryContextError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return invalidQuery("the query exceeded the %s time limit", s.queryTimeout)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return invalidQuery("%s", err.Error())
}

// ValidateQuery accepts exactly one SELECT, WITH, or VALUES statement and
// returns it without a trailing semicolon. The connection is read-only, so
// this check exists to reject statements such as ATTACH that SQLite allows
// on read-only connections.
func ValidateQuery(query string) (string, error) {
	if len(query) > MaxQueryBytes {
		return "", invalidQuery("the query is longer than %d bytes", MaxQueryBytes)
	}
	end, err := statementEnd(query)
	if err != nil {
		return "", err
	}
	statement := strings.TrimSpace(query[:end])
	keyword := strings.ToUpper(firstKeyword(statement))
	switch keyword {
	case "SELECT", "WITH", "VALUES":
		return statement, nil
	case "":
		return "", invalidQuery("the query is empty")
	default:
		return "", invalidQuery("only SELECT, WITH, or VALUES statements are allowed, not %s", keyword)
	}
}

// statementEnd returns the end of the first statement, rejecting anything
// but whitespace and comments after its semicolon.
func statementEnd(query string) (int, error) {
	for i := 0; i < len(query); {
		switch c := query[i]; {
		case c == '\'' || c == '"' || c == '`':
			i = skipQuoted(query, i, c)
		case c == '[':
			i = skipQuoted(query, i, ']')
		case c == '-' && strings.HasPrefix(query[i:], "--"):
			i = skipLineComment(query, i)
		case c == '/' && strings.HasPrefix(query[i:], "/*"):
			i = skipBlockComment(query, i)
		case c == ';':
			if strings.TrimSpace(stripComments(query[i+1:])) != "" {
				return 0, invalidQuery("only one statement is allowed")
			}
			return i, nil
		default:
			i++
		}
	}
	return len(query), nil
}

func skipQuoted(query string, start int, closing byte) int {
	for i := start + 1; i < len(query); i++ {
		if query[i] != closing {
			continue
		}
		// A doubled quote escapes itself; brackets have no escape.
		if closing != ']' && i+1 < len(query) && query[i+1] == closing {
			i++
			continue
		}
		return i + 1
	}
	return len(query)
}

func skipLineComment(query string, start int) int {
	if end := strings.IndexByte(query[start:], '\n'); end >= 0 {
		return start + end + 1
	}
	return len(query)
}

func skipBlockComment(query string, start int) int {
	if end := strings.Index(query[start+2:], "*/"); end >= 0 {
		return start + 2 + end + 2
	}
	return len(query)
}

func stripComments(text string) string {
	var stripped strings.Builder
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], "--"):
			i = skipLineComment(text, i)
		case strings.HasPrefix(text[i:], "/*"):
			i = skipBlockComment(text, i)
		default:
			stripped.WriteByte(text[i])
			i++
		}
	}
	return stripped.String()
}

func firstKeyword(statement string) string {
	text := strings.TrimLeftFunc(stripLeadingComments(statement), unicode.IsSpace)
	end := strings.IndexFunc(text, func(r rune) bool { return !unicode.IsLetter(r) })
	if end < 0 {
		return text
	}
	return text[:end]
}

func stripLeadingComments(text string) string {
	for {
		text = strings.TrimLeftFunc(text, unicode.IsSpace)
		switch {
		case strings.HasPrefix(text, "--"):
			text = text[skipLineComment(text, 0):]
		case strings.HasPrefix(text, "/*"):
			text = text[skipBlockComment(text, 0):]
		default:
			return text
		}
	}
}

// jsonValue converts a scanned SQLite value to a JSON-safe value, capping
// text at maxChars characters.
func jsonValue(value any, maxChars int) (any, bool) {
	switch typed := value.(type) {
	case nil, bool:
		return typed, false
	case int64:
		if typed > maxExactInteger || typed < -maxExactInteger {
			return strconv.FormatInt(typed, 10), false
		}
		return typed, false
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return fmt.Sprint(typed), false
		}
		return typed, false
	case string:
		return capChars(typed, maxChars)
	case []byte:
		if utf8.Valid(typed) {
			return capChars(string(typed), maxChars)
		}
		return fmt.Sprintf("<blob %d bytes>", len(typed)), false
	case time.Time:
		return formatTime(typed), false
	default:
		return capChars(fmt.Sprint(typed), maxChars)
	}
}

func capChars(value string, maxChars int) (string, bool) {
	if len(value) <= maxChars {
		return value, false
	}
	count := utf8.RuneCountInString(value)
	if count <= maxChars {
		return value, false
	}
	end := 0
	for i := 0; i < maxChars; i++ {
		_, size := utf8.DecodeRuneInString(value[end:])
		end += size
	}
	return value[:end] + fmt.Sprintf("… [+%d chars]", count-maxChars), true
}
