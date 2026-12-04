package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
)

const (
	// Results with only short single-line values print as a table; others
	// print one record per row so multi-line content stays readable.
	maxTableColumns   = 10
	maxTableCellChars = 120
)

func formatQueryResult(result agent.ConversationQueryResult, currentID string, maxRows, maxCellChars int) string {
	var out strings.Builder
	header := fmt.Sprintf("%d row%s", len(result.Rows), plural(len(result.Rows)))
	if currentID != "" {
		header = "Current conversation: `" + currentID + "` · " + header
	}
	fmt.Fprintf(&out, "%s · %d ms\n", header, result.ElapsedMs)
	if len(result.Rows) == 0 {
		out.WriteString("\n(no rows)\n")
	} else if tabular(result) {
		writeTable(&out, result)
	} else {
		writeRecords(&out, result)
	}
	var notes []string
	if result.Truncated {
		notes = append(notes, fmt.Sprintf("More rows are available than max_rows (%d); narrow the WHERE clause, add LIMIT/OFFSET, or aggregate.", maxRows))
	}
	if result.TruncatedCells > 0 {
		notes = append(notes, fmt.Sprintf("%d value%s were cut at max_cell_chars (%d); select substr(column, start, length) to read the rest.", result.TruncatedCells, plural(result.TruncatedCells), maxCellChars))
	}
	if result.IndexPending > 0 {
		notes = append(notes, fmt.Sprintf("%d conversation%s not indexed yet, so recent activity may be missing.", result.IndexPending, plural(result.IndexPending)))
	}
	for _, note := range notes {
		out.WriteString("\nNote: " + note)
	}
	return strings.TrimRight(out.String(), "\n")
}

func tabular(result agent.ConversationQueryResult) bool {
	if len(result.Columns) > maxTableColumns {
		return false
	}
	for _, row := range result.Rows {
		for _, value := range row {
			formatted := formatValue(value)
			if len(formatted) > maxTableCellChars || strings.ContainsAny(formatted, "\n\r") {
				return false
			}
		}
	}
	return true
}

func writeTable(out *strings.Builder, result agent.ConversationQueryResult) {
	out.WriteString("\n| " + strings.Join(escapeCells(result.Columns), " | ") + " |\n")
	out.WriteString("|" + strings.Repeat(" --- |", len(result.Columns)) + "\n")
	for _, row := range result.Rows {
		cells := make([]string, len(row))
		for i, value := range row {
			cells[i] = formatValue(value)
		}
		out.WriteString("| " + strings.Join(escapeCells(cells), " | ") + " |\n")
	}
}

// writeRecords prints one block per row, omitting NULL values and putting
// multi-line values on their own lines.
func writeRecords(out *strings.Builder, result agent.ConversationQueryResult) {
	for i, row := range result.Rows {
		fmt.Fprintf(out, "\n--- row %d ---\n", i+1)
		for j, value := range row {
			if value == nil || j >= len(result.Columns) {
				continue
			}
			formatted := formatValue(value)
			if strings.ContainsAny(formatted, "\n\r") {
				fmt.Fprintf(out, "%s:\n%s\n", result.Columns[j], strings.TrimRight(formatted, "\n"))
			} else {
				fmt.Fprintf(out, "%s: %s\n", result.Columns[j], formatted)
			}
		}
	}
}

func formatValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "NULL"
	case string:
		return typed
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprint(typed)
	}
}

func escapeCells(cells []string) []string {
	escaped := make([]string, len(cells))
	for i, cell := range cells {
		escaped[i] = strings.ReplaceAll(cell, "|", `\|`)
	}
	return escaped
}
