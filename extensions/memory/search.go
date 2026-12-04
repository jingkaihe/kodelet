package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
)

const (
	defaultSearchLimit     = 8
	maxSearchLimit         = 25
	maxHitsPerConversation = 3
	// maxRankedMatches bounds the in-scope FTS matches ranked per search, so
	// snippets are built for at most this many events.
	maxRankedMatches = 2000
)

var eventKinds = []string{"text", "thinking", "tool-use", "tool-result", "compaction", "notice"}

type searchTerm struct {
	Text   string
	Phrase bool
}

type searchRequest struct {
	Query          string
	Terms          []searchTerm
	CWD            string
	Kinds          []string
	CurrentID      string
	IncludeCurrent bool
	Limit          int
}

type searchHit struct {
	EntryIndex int    `json:"entry_index"`
	Role       string `json:"role"`
	Kind       string `json:"kind"`
	ToolName   string `json:"tool_name,omitempty"`
	Snippet    string `json:"snippet"`
}

type searchConversation struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	CWD       string      `json:"cwd,omitempty"`
	UpdatedAt string      `json:"updated_at"`
	HitCount  int         `json:"hit_count"`
	Hits      []searchHit `json:"hits"`
}

type searchHits struct {
	Conversations []searchConversation
	Total         int
	IndexPending  int
}

func newSearchRequest(in searchInput, currentID string) (searchRequest, error) {
	request := searchRequest{
		Query:          strings.TrimSpace(in.Query),
		CWD:            strings.TrimSpace(in.CWD),
		CurrentID:      strings.TrimSpace(currentID),
		IncludeCurrent: in.IncludeCurrent,
		Limit:          in.Limit,
	}
	request.Terms = parseSearchTerms(request.Query)
	if len(request.Terms) == 0 {
		return request, errors.New("query must contain at least one word to search for")
	}
	switch {
	case request.Limit == 0:
		request.Limit = defaultSearchLimit
	case request.Limit < 1 || request.Limit > maxSearchLimit:
		return request, errors.Errorf("limit must be between 1 and %d", maxSearchLimit)
	}
	for _, kind := range in.Kinds {
		kind = strings.TrimSpace(kind)
		if !slices.Contains(eventKinds, kind) {
			return request, errors.Errorf("unknown event kind %q; use %s", kind, strings.Join(eventKinds, ", "))
		}
		if !slices.Contains(request.Kinds, kind) {
			request.Kinds = append(request.Kinds, kind)
		}
	}
	return request, nil
}

// parseSearchTerms splits a query into bare words and "quoted phrases".
// Unbalanced quotes fall back to bare words. Terms without letters or
// digits are dropped because FTS5 cannot match them.
func parseSearchTerms(input string) []searchTerm {
	var terms []searchTerm
	var current strings.Builder
	inPhrase := false
	flush := func(phrase bool) {
		text := strings.TrimSpace(current.String())
		current.Reset()
		if strings.IndexFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0 {
			terms = append(terms, searchTerm{Text: text, Phrase: phrase})
		}
	}
	for _, r := range input {
		switch {
		case r == '"':
			flush(inPhrase)
			inPhrase = !inPhrase
		case unicode.IsSpace(r) && !inPhrase:
			flush(false)
		default:
			current.WriteRune(r)
		}
	}
	if inPhrase {
		terms = nil
		current.Reset()
		for _, word := range strings.Fields(strings.ReplaceAll(input, `"`, " ")) {
			current.WriteString(word)
			flush(false)
		}
		return terms
	}
	flush(false)
	return terms
}

// matchExpression quotes every term so user input never becomes FTS5
// syntax. Bare words match as prefixes; phrases match exactly.
func (r searchRequest) matchExpression(anyTerm bool) string {
	parts := make([]string, 0, len(r.Terms))
	for _, term := range r.Terms {
		part := `"` + strings.ReplaceAll(term.Text, `"`, `""`) + `"`
		if !term.Phrase {
			part += "*"
		}
		parts = append(parts, part)
	}
	operator := " AND "
	if anyTerm {
		operator = " OR "
	}
	return strings.Join(parts, operator)
}

// SQL ranks events by BM25, demoting tool calls, tool output, and thinking
// relative to prose, then groups the best hits by conversation. Filters apply
// before the match limit, so out-of-scope events cannot crowd out matches.
// CROSS JOIN keeps the full-text index as the outer loop, so it returns
// matches in rank order and snippets are built only for those kept.
func (r searchRequest) SQL(anyTerm bool) string {
	filters := []string{"1"}
	if len(r.Kinds) > 0 {
		quoted := make([]string, len(r.Kinds))
		for i, kind := range r.Kinds {
			quoted[i] = sqlString(kind)
		}
		filters = append(filters, "e.kind IN ("+strings.Join(quoted, ", ")+")")
	} else {
		filters = append(filters, "e.kind <> 'thinking'")
	}
	if r.CWD != "" {
		filters = append(filters, "e.conversation_id IN (SELECT id FROM conversations WHERE cwd = "+sqlString(r.CWD)+")")
	}
	if r.CurrentID != "" && !r.IncludeCurrent {
		// Skip what the agent can already see: this conversation's latest
		// segment, which restates the question, and its child agents, such
		// as memory_recall runs. History from before compaction stays
		// searchable because it is no longer in context. An unindexed
		// conversation has no segment_count, so all of it is skipped.
		current := sqlString(r.CurrentID)
		filters = append(filters,
			"NOT (e.conversation_id = "+current+" AND e.segment >= (SELECT segment_count - 1 FROM conversations WHERE id = "+current+"))",
			"e.conversation_id NOT IN (SELECT id FROM conversations WHERE parent_id = "+current+")")
	}
	return fmt.Sprintf(`WITH hits AS MATERIALIZED (
	SELECT e.conversation_id, e.entry_index, e.role, e.kind, e.tool_name,
		snippet(events_fts, 0, '**', '**', '…', 24) AS snippet,
		events_fts.rank * CASE WHEN e.kind IN ('text', 'compaction') THEN 1.0 ELSE 0.6 END AS score
	FROM events_fts CROSS JOIN events e ON e.id = events_fts.rowid
	WHERE events_fts MATCH %s AND %s
	ORDER BY events_fts.rank LIMIT %d
), ranked AS (
	SELECT h.*,
		ROW_NUMBER() OVER (PARTITION BY h.conversation_id ORDER BY h.score, h.entry_index) AS hit_rank,
		COUNT(*) OVER (PARTITION BY h.conversation_id) AS hit_count,
		MIN(h.score) OVER (PARTITION BY h.conversation_id) AS best
	FROM hits h
), top AS (
	SELECT conversation_id, best FROM ranked WHERE hit_rank = 1 ORDER BY best, conversation_id LIMIT %d
)
SELECT r.conversation_id, c.title, c.cwd, c.updated_at, r.hit_count, r.entry_index, r.role, r.kind, r.tool_name, r.snippet,
	(SELECT count(DISTINCT conversation_id) FROM hits) AS total
FROM top t
JOIN ranked r ON r.conversation_id = t.conversation_id
JOIN conversations c ON c.id = r.conversation_id
WHERE r.hit_rank <= %d
ORDER BY t.best, r.conversation_id, r.hit_rank`,
		sqlString(r.matchExpression(anyTerm)), strings.Join(filters, " AND "), maxRankedMatches,
		r.Limit, maxHitsPerConversation)
}

// sqlString quotes a SQL string literal.
func sqlString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func parseSearchHits(result agent.ConversationQueryResult) (searchHits, error) {
	index := make(map[string]int, len(result.Columns))
	for i, column := range result.Columns {
		index[column] = i
	}
	for _, column := range []string{"conversation_id", "title", "cwd", "updated_at", "hit_count", "entry_index", "role", "kind", "tool_name", "snippet", "total"} {
		if _, ok := index[column]; !ok {
			return searchHits{}, errors.Errorf("search result is missing column %s", column)
		}
	}
	hits := searchHits{IndexPending: result.IndexPending}
	for _, row := range result.Rows {
		value := func(column string) any { return row[index[column]] }
		id := text(value("conversation_id"))
		if len(hits.Conversations) == 0 || hits.Conversations[len(hits.Conversations)-1].ID != id {
			hits.Conversations = append(hits.Conversations, searchConversation{
				ID:        id,
				Title:     text(value("title")),
				CWD:       text(value("cwd")),
				UpdatedAt: text(value("updated_at")),
				HitCount:  number(value("hit_count")),
			})
		}
		conversation := &hits.Conversations[len(hits.Conversations)-1]
		conversation.Hits = append(conversation.Hits, searchHit{
			EntryIndex: number(value("entry_index")),
			Role:       text(value("role")),
			Kind:       text(value("kind")),
			ToolName:   text(value("tool_name")),
			Snippet:    text(value("snippet")),
		})
		hits.Total = number(value("total"))
	}
	return hits, nil
}

func formatSearchResult(request searchRequest, hits searchHits, anyTerm bool) string {
	var out strings.Builder
	scope := ""
	if request.CWD != "" {
		scope = " in `" + request.CWD + "`"
	}
	if len(hits.Conversations) == 0 {
		fmt.Fprintf(&out, "No events%s match `%s`.\n", scope, request.Query)
		out.WriteString("Try fewer or different words, a prefix such as deploy*, or memory_query with content LIKE '%text%' for punctuation-heavy strings.")
		writePending(&out, hits.IndexPending)
		return out.String()
	}
	if anyTerm {
		out.WriteString("No single event contained every term, so these events match any of them.\n")
	}
	fmt.Fprintf(&out, "Found %d conversation%s%s with events matching `%s`", hits.Total, plural(hits.Total), scope, request.Query)
	if hits.Total > len(hits.Conversations) {
		fmt.Fprintf(&out, "; showing the best %d", len(hits.Conversations))
	}
	out.WriteString(". Cite hits as `<conversation_id> #<entry_index>`.\n")
	for i, conversation := range hits.Conversations {
		title := strings.TrimSpace(conversation.Title)
		if title == "" {
			title = "(untitled)"
		}
		if conversation.ID == request.CurrentID {
			if request.IncludeCurrent {
				title += " (this conversation)"
			} else {
				title += " (this conversation, from before compaction)"
			}
		}
		fmt.Fprintf(&out, "\n%d. `%s` - %s\n", i+1, conversation.ID, oneLine(title))
		details := []string{"updated " + conversation.UpdatedAt + " UTC"}
		if conversation.CWD != "" {
			details = append(details, conversation.CWD)
		}
		details = append(details, fmt.Sprintf("%d matching event%s", conversation.HitCount, plural(conversation.HitCount)))
		fmt.Fprintf(&out, "   %s\n", strings.Join(details, " · "))
		for _, hit := range conversation.Hits {
			label := hit.Role + " " + hit.Kind
			if hit.ToolName != "" {
				label += " " + hit.ToolName
			}
			fmt.Fprintf(&out, "   - #%d %s: %s\n", hit.EntryIndex, label, oneLine(hit.Snippet))
		}
	}
	first := hits.Conversations[0]
	entry := first.Hits[0].EntryIndex
	fmt.Fprintf(&out, "\nRead the events around a hit with memory_query, for example:\nSELECT entry_index, role, kind, tool_name, content FROM events WHERE conversation_id = %s AND entry_index BETWEEN %d AND %d ORDER BY entry_index",
		sqlString(first.ID), max(0, entry-3), entry+6)
	writePending(&out, hits.IndexPending)
	return out.String()
}

func searchStructuredContent(request searchRequest, hits searchHits, anyTerm bool) map[string]any {
	conversations := hits.Conversations
	if conversations == nil {
		conversations = []searchConversation{}
	}
	return map[string]any{
		"query":         request.Query,
		"cwd":           request.CWD,
		"any_term":      anyTerm,
		"total":         hits.Total,
		"index_pending": hits.IndexPending,
		"conversations": conversations,
	}
}

func writePending(out *strings.Builder, pending int) {
	if pending > 0 {
		fmt.Fprintf(out, "\nNote: %d conversation%s not indexed yet, so recent activity may be missing.", pending, plural(pending))
	}
}

func text(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprint(typed)
	}
}

func number(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case string:
		parsed, _ := strconv.Atoi(typed)
		return parsed
	default:
		return 0
	}
}

func oneLine(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func plural(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}
