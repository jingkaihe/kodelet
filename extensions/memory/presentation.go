package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
	"github.com/jingkaihe/kodelet/sdk/go/extension"
)

const (
	// maxPresentationBytes keeps the body below the host's extension output
	// limit, so the host never cuts it mid-table or mid-fence.
	maxPresentationBytes = 48 * 1024
	// maxPresentationValueChars bounds one long value in the body; the
	// model-facing content is unaffected.
	maxPresentationValueChars = 4000
	// maxInlineValueChars keeps a record's short values on one line.
	maxInlineValueChars = 80
	maxSummarySQLTables = 3
)

var (
	queriedTablePattern = regexp.MustCompile(`(?i)\b(?:from|join)\s+([a-z_][a-z0-9_]*)`)
	eventLogTables      = []string{"events", "conversations", "events_fts"}
	markdownEscaper     = strings.NewReplacer(
		`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
		"<", `\<`, ">", `\>`, "|", `\|`, "#", `\#`, "~", `\~`,
	)
)

// presentationData wraps a presentation as tool result data.
func presentationData(presentation extension.Presentation) map[string]any {
	return map[string]any{"presentation": presentation}
}

// queryPresentation renders a query result for people: the SQL, then the rows
// as a table when every value is short, or as records otherwise.
func queryPresentation(sql string, result agent.ConversationQueryResult) extension.Presentation {
	var body strings.Builder
	body.WriteString(fencedBlock("sql", sql))
	shown := len(result.Rows)
	switch {
	case len(result.Rows) == 0:
		body.WriteString("\n_No rows._\n")
	case tabular(result):
		shown = writeMarkdownTable(&body, result)
	default:
		shown = writeMarkdownRecords(&body, result)
	}
	var notes []string
	if shown < len(result.Rows) {
		notes = append(notes, fmt.Sprintf("Showing %d of %d rows here; the agent received all of them.", shown, len(result.Rows)))
	}
	if result.Truncated {
		notes = append(notes, "The query matched more rows than it returned.")
	}
	if result.TruncatedCells > 0 {
		verb := "were"
		if result.TruncatedCells == 1 {
			verb = "was"
		}
		notes = append(notes, fmt.Sprintf("%d long value%s %s shortened for the agent.", result.TruncatedCells, plural(result.TruncatedCells), verb))
	}
	if result.IndexPending > 0 {
		notes = append(notes, fmt.Sprintf("%d conversation%s not indexed yet.", result.IndexPending, plural(result.IndexPending)))
	}
	if len(notes) > 0 {
		body.WriteString("\n_" + strings.Join(notes, " ") + "_\n")
	}
	return extension.Presentation{
		Summary: querySummary(sql, len(result.Rows), result.Truncated),
		Body:    strings.TrimRight(body.String(), "\n"),
		Format:  "markdown",
	}
}

// failedQueryPresentation shows the SQL that failed. Hosts mark the call as
// failed and show the error, so the summary does not repeat either.
func failedQueryPresentation(sql string) extension.Presentation {
	return extension.Presentation{
		Summary: "Memory query" + tableSuffix(sql),
		Body:    strings.TrimRight(fencedBlock("sql", sql), "\n"),
		Format:  "markdown",
	}
}

func querySummary(sql string, rows int, truncated bool) string {
	count := fmt.Sprintf("%d row%s", rows, plural(rows))
	switch {
	case rows == 0:
		count = "no rows"
	case truncated:
		count = fmt.Sprintf("first %d rows", rows)
	}
	return "Queried memory" + tableSuffix(sql) + " · " + count
}

// tableSuffix names the event log tables a query reads, such as " (events)".
func tableSuffix(sql string) string {
	var tables []string
	for _, match := range queriedTablePattern.FindAllStringSubmatch(sql, -1) {
		table := strings.ToLower(match[1])
		if slices.Contains(eventLogTables, table) && !slices.Contains(tables, table) {
			tables = append(tables, table)
		}
	}
	if len(tables) == 0 {
		return ""
	}
	if len(tables) > maxSummarySQLTables {
		tables = tables[:maxSummarySQLTables]
	}
	return " (" + strings.Join(tables, ", ") + ")"
}

func writeMarkdownTable(body *strings.Builder, result agent.ConversationQueryResult) int {
	numeric := make([]bool, len(result.Columns))
	for i := range result.Columns {
		numeric[i] = numericColumn(result.Rows, i)
	}
	var table strings.Builder
	table.WriteString("\n| ")
	for i, column := range result.Columns {
		if i > 0 {
			table.WriteString(" | ")
		}
		table.WriteString(markdownEscaper.Replace(column))
	}
	table.WriteString(" |\n|")
	for i := range result.Columns {
		if numeric[i] {
			table.WriteString(" ---: |")
		} else {
			table.WriteString(" --- |")
		}
	}
	table.WriteString("\n")
	shown := 0
	for _, row := range result.Rows {
		var line strings.Builder
		line.WriteString("| ")
		for i, value := range row {
			if i > 0 {
				line.WriteString(" | ")
			}
			line.WriteString(markdownCell(value))
		}
		line.WriteString(" |\n")
		if shown > 0 && body.Len()+table.Len()+line.Len() > maxPresentationBytes {
			break
		}
		table.WriteString(line.String())
		shown++
	}
	body.WriteString(table.String())
	return shown
}

// writeMarkdownRecords prints one block per row: short values on a single
// line, then each long or multi-line value in its own fenced block.
func writeMarkdownRecords(body *strings.Builder, result agent.ConversationQueryResult) int {
	shown := 0
	for index, row := range result.Rows {
		var record strings.Builder
		var short []string
		var long []string
		for i, value := range row {
			if value == nil || i >= len(result.Columns) {
				continue
			}
			text := formatValue(value)
			if strings.ContainsAny(text, "\n\r") || utf8.RuneCountInString(text) > maxInlineValueChars {
				long = append(long, codeSpan(result.Columns[i])+"\n\n"+fencedBlock("text", shortenValue(text)))
				continue
			}
			short = append(short, codeSpan(result.Columns[i])+" "+markdownEscaper.Replace(text))
		}
		fmt.Fprintf(&record, "\n**Row %d**", index+1)
		if len(short) > 0 {
			record.WriteString(" · " + strings.Join(short, " · "))
		}
		record.WriteString("\n")
		for _, block := range long {
			record.WriteString("\n" + block)
		}
		if shown > 0 && body.Len()+record.Len() > maxPresentationBytes {
			break
		}
		body.WriteString(record.String())
		shown++
	}
	return shown
}

func numericColumn(rows [][]any, column int) bool {
	seen := false
	for _, row := range rows {
		if column >= len(row) || row[column] == nil {
			continue
		}
		if _, ok := row[column].(float64); !ok {
			return false
		}
		seen = true
	}
	return seen
}

func markdownCell(value any) string {
	if value == nil {
		return "_null_"
	}
	return markdownEscaper.Replace(formatValue(value))
}

func shortenValue(text string) string {
	count := utf8.RuneCountInString(text)
	if count <= maxPresentationValueChars {
		return text
	}
	runes := []rune(text)
	return string(runes[:maxPresentationValueChars]) + fmt.Sprintf("\n… %d more characters", count-maxPresentationValueChars)
}

// fencedBlock fences text with more backticks than any run inside it.
func fencedBlock(language, text string) string {
	fence := strings.Repeat("`", max(3, longestBacktickRun(text)+1))
	return fence + language + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}

// codeSpan renders text literally; Markdown escapes do not apply inside code
// spans, so the delimiter is longer than any backtick run instead.
func codeSpan(text string) string {
	delimiter := strings.Repeat("`", longestBacktickRun(text)+1)
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
		text = " " + text + " "
	}
	return delimiter + text + delimiter
}

func longestBacktickRun(text string) int {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}
