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
// as a table when every value is short, as transcript entries when they are
// events, or as records otherwise.
func queryPresentation(sql string, result agent.ConversationQueryResult) extension.Presentation {
	var body strings.Builder
	body.WriteString(fencedBlock("sql", sql))
	shown := len(result.Rows)
	switch {
	case len(result.Rows) == 0:
		body.WriteString("\n_No rows._\n")
	case tabular(result):
		shown = writeMarkdownTable(&body, result)
	case slices.Contains(result.Columns, "kind") && slices.Contains(result.Columns, "content"):
		shown = writeRows(&body, result.Rows, func(index int, row []any) string {
			return eventBlock(index, result.Columns, row)
		})
	default:
		shown = writeRows(&body, result.Rows, func(index int, row []any) string {
			return recordBlock(index, result.Columns, row)
		})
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

// writeRows appends one block per row while the body stays within the host
// limit, and returns how many rows it showed. The first row always shows.
func writeRows(body *strings.Builder, rows [][]any, block func(index int, row []any) string) int {
	shown := 0
	for index, row := range rows {
		text := block(index, row)
		if shown > 0 && body.Len()+len(text) > maxPresentationBytes {
			break
		}
		body.WriteString(text)
		shown++
	}
	return shown
}

// recordBlock prints a row's short values on its header line, then each long
// or multi-line value in its own fenced block.
func recordBlock(index int, columns []string, row []any) string {
	return fmt.Sprintf("\n**Row %d**", index+1) + recordValues(columns, row, nil, "")
}

// recordValues formats a row's values to follow its header, skipping NULLs and
// the columns in skip. content, if any, goes before the long values.
func recordValues(columns []string, row []any, skip map[int]bool, content string) string {
	var short, long []string
	for i, value := range row {
		if value == nil || i >= len(columns) || skip[i] {
			continue
		}
		text := formatValue(value)
		label := markdownEscaper.Replace(columns[i])
		if strings.ContainsAny(text, "\n\r") || utf8.RuneCountInString(text) > maxInlineValueChars {
			long = append(long, label+":\n\n"+fencedBlock("text", shortenValue(text)))
			continue
		}
		short = append(short, label+": "+markdownEscaper.Replace(text))
	}
	var block strings.Builder
	if len(short) > 0 {
		block.WriteString(" · " + strings.Join(short, " · "))
	}
	block.WriteString("\n")
	if content != "" {
		block.WriteString("\n" + content)
	}
	for _, value := range long {
		block.WriteString("\n" + value)
	}
	return block.String()
}

// eventBlock prints an events row like a transcript entry: a header naming
// the entry, then its content. Messages, thinking and compaction summaries are
// Markdown; tool input and output are code. Other columns follow as in
// recordBlock.
func eventBlock(index int, columns []string, row []any) string {
	used := make(map[int]bool)
	field := func(name string) any {
		i := slices.Index(columns, name)
		if i < 0 || i >= len(row) {
			return nil
		}
		used[i] = true
		return row[i]
	}
	var header []string
	if value := field("entry_index"); value != nil {
		header = append(header, "#"+markdownEscaper.Replace(formatValue(value)))
	}
	for _, name := range []string{"role", "kind", "tool_name"} {
		if value := field(name); value != nil {
			header = append(header, markdownEscaper.Replace(formatValue(value)))
		}
	}
	if value := field("is_error"); value != nil && formatValue(value) != "0" {
		header = append(header, "failed")
	}
	if len(header) == 0 {
		header = append(header, fmt.Sprintf("Row %d", index+1))
	}
	var content string
	if value := field("content"); value != nil && strings.TrimSpace(formatValue(value)) != "" {
		text := shortenValue(strings.ReplaceAll(formatValue(value), "\r\n", "\n"))
		kind := formatValue(field("kind"))
		switch {
		case kind == "tool-use" && formatValue(field("tool_name")) == "code_execute" && strings.HasPrefix(text, "code: "):
			content = fencedBlock("javascript", strings.TrimPrefix(text, "code: "))
		case kind == "tool-use" || kind == "tool-result":
			content = fencedBlock("text", text)
		default:
			content = blockquote(text)
		}
	}
	return "\n**" + strings.Join(header, " · ") + "**" + recordValues(columns, row, used, content)
}

// blockquote quotes Markdown so it renders as one block under its header.
func blockquote(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + line
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func numericColumn(rows [][]any, column int) bool {
	seen := false
	for _, row := range rows {
		if column >= len(row) || row[column] == nil {
			continue
		}
		switch row[column].(type) {
		case int64, float64:
		default:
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
