package main

// Output schemas describe each tool's StructuredContent, so code mode can
// type replies and scripts read rows from reply.data instead of parsing text.
// Keep them in step with the maps built in memory.go and search.go.

func object(required []string, properties map[string]any) map[string]any {
	return map[string]any{"type": "object", "required": required, "properties": properties}
}

func arrayOf(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}

func typed(name string) map[string]any {
	return map[string]any{"type": name}
}

var queryOutputSchema = object(
	[]string{"columns", "rows", "truncated", "truncated_cells", "index_pending", "current_conversation_id"},
	map[string]any{
		"columns": arrayOf(typed("string")),
		// One array per row, in column order.
		"rows":                    arrayOf(arrayOf(map[string]any{"type": []string{"string", "number", "boolean", "null"}})),
		"truncated":               typed("boolean"),
		"truncated_cells":         typed("integer"),
		"index_pending":           typed("integer"),
		"current_conversation_id": typed("string"),
	},
)

var searchOutputSchema = object(
	[]string{"query", "cwd", "any_term", "total", "index_pending", "conversations"},
	map[string]any{
		"query":         typed("string"),
		"cwd":           typed("string"),
		"any_term":      typed("boolean"),
		"total":         typed("integer"),
		"index_pending": typed("integer"),
		"conversations": arrayOf(object(
			[]string{"id", "title", "updated_at", "hit_count", "hits"},
			map[string]any{
				"id":         typed("string"),
				"title":      typed("string"),
				"cwd":        typed("string"),
				"updated_at": typed("string"),
				"hit_count":  typed("integer"),
				"hits": arrayOf(object(
					[]string{"entry_index", "role", "kind", "snippet"},
					map[string]any{
						"entry_index": typed("integer"),
						"role":        typed("string"),
						"kind":        typed("string"),
						"tool_name":   typed("string"),
						"snippet":     typed("string"),
					},
				)),
			},
		)),
	},
)
