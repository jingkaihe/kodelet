package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"

	"github.com/jingkaihe/kodelet/pkg/conversations/eventlog"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

var conversationQueryCmd = &cobra.Command{
	Use:   "query <sql>",
	Short: "Query saved conversations with read-only SQL",
	Long: `Run one read-only SQL statement (SELECT, WITH, or VALUES) against the daemon's conversation event log.

The event log holds every saved conversation as one row per transcript entry: user and assistant text, thinking, tool calls, tool output, and compaction summaries. entry_index matches the positions 'kodelet conversation search' reports. Times are UTC in SQLite's datetime format. content_bytes is each event's size in bytes; read long content in pieces with substr(content, start, length).

Tables:
  ` + strings.ReplaceAll(eventlog.Schema, "\n", "\n  ") + `

kind is text, thinking, tool-use, tool-result, compaction, or notice. Queries run on a read-only database that holds only these tables, time out after 10 seconds, and return at most --max-rows rows.`,
	Example: `  kodelet conversation query "SELECT id, title, updated_at FROM conversations ORDER BY updated_at DESC LIMIT 5"
  kodelet conversation query "SELECT conversation_id, entry_index, snippet(events_fts, 0, '[', ']', '…', 12) FROM events_fts JOIN events ON events.id = events_fts.rowid WHERE events_fts MATCH 'migration' LIMIT 10"
  kodelet conversation query --json "SELECT tool_name, count(*) FROM events WHERE kind = 'tool-result' AND is_error GROUP BY tool_name"`,
	Args: cobra.MinimumNArgs(1),
	RunE: runRemoteConversationCommand,
}

func init() {
	conversationQueryCmd.Flags().Int("max-rows", convtypes.DefaultEventQueryRows, fmt.Sprintf("Maximum rows to return (1-%d)", convtypes.MaxEventQueryRows))
	conversationQueryCmd.Flags().Int("max-cell-chars", convtypes.DefaultEventQueryCellChars, fmt.Sprintf("Maximum characters per text value (1-%d)", convtypes.MaxEventQueryCellChars))
	conversationQueryCmd.Flags().Bool("json", false, "Output in JSON format")
}

func conversationQueryRequest(cmd *cobra.Command, args []string) (convtypes.EventQueryRequest, error) {
	request := convtypes.EventQueryRequest{SQL: strings.TrimSpace(strings.Join(args, " "))}
	request.MaxRows, _ = cmd.Flags().GetInt("max-rows")
	request.MaxCellChars, _ = cmd.Flags().GetInt("max-cell-chars")
	switch {
	case request.SQL == "":
		return request, errors.New("the query must not be empty")
	case request.MaxRows < 1 || request.MaxRows > convtypes.MaxEventQueryRows:
		return request, errors.Errorf("--max-rows must be between 1 and %d", convtypes.MaxEventQueryRows)
	case request.MaxCellChars < 1 || request.MaxCellChars > convtypes.MaxEventQueryCellChars:
		return request, errors.Errorf("--max-cell-chars must be between 1 and %d", convtypes.MaxEventQueryCellChars)
	}
	return request, nil
}

func renderConversationQuery(w io.Writer, result convtypes.EventQueryResponse, jsonOutput bool) error {
	if jsonOutput {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return errors.Wrap(encoder.Encode(result), "failed to encode query result")
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, strings.Join(result.Columns, "\t"))
	for _, row := range result.Rows {
		cells := make([]string, len(row))
		for i, value := range row {
			cells[i] = formatQueryCell(value)
		}
		fmt.Fprintln(table, strings.Join(cells, "\t"))
	}
	if err := table.Flush(); err != nil {
		return errors.Wrap(err, "failed to write query result")
	}
	footer := fmt.Sprintf("(%d row%s", len(result.Rows), plural(len(result.Rows)))
	if result.Truncated {
		footer += "; more rows available, raise --max-rows or add LIMIT/OFFSET"
	}
	if result.TruncatedCells > 0 {
		footer += fmt.Sprintf("; %d value%s cut at --max-cell-chars", result.TruncatedCells, plural(result.TruncatedCells))
	}
	if result.IndexPending > 0 {
		footer += fmt.Sprintf("; %d conversation%s not indexed yet", result.IndexPending, plural(result.IndexPending))
	}
	_, err := fmt.Fprintln(w, footer+")")
	return errors.Wrap(err, "failed to write query result")
}

// formatQueryCell keeps each row on one line: newlines and tabs are escaped.
func formatQueryCell(value any) string {
	switch typed := value.(type) {
	case nil:
		return "NULL"
	case string:
		return strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\t", "\\t", "\r", "\\r").Replace(typed)
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprint(typed)
	default:
		return fmt.Sprint(typed)
	}
}

func plural(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}
