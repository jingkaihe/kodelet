package main

import (
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/jingkaihe/kodelet/sdk/go/extension/extensiontest"
)

// requireMatchesSchema checks structured content after a JSON round trip, as
// code mode validates it against the declared output schema.
func requireMatchesSchema(t *testing.T, schema map[string]any, content any) {
	t.Helper()
	raw, err := json.Marshal(schema)
	require.NoError(t, err)
	var parsed jsonschema.Schema
	require.NoError(t, json.Unmarshal(raw, &parsed))
	resolved, err := parsed.Resolve(nil)
	require.NoError(t, err)
	data, err := json.Marshal(content)
	require.NoError(t, err)
	var instance any
	require.NoError(t, json.Unmarshal(data, &instance))
	require.NoError(t, resolved.Validate(instance), string(data))
}

func TestToolsDeclareOutputSchemas(t *testing.T) {
	h := extensiontest.New(newExtension(&fakeQuerier{}, noRecall), nil)
	defer h.Close()
	initialized, err := h.Initialize(t.Context(), initializeParams(map[string]any{}))
	require.NoError(t, err)
	schemas := map[string]map[string]any{}
	for _, tool := range initialized.Tools {
		schemas[tool.Name] = tool.OutputSchema
	}
	for name, want := range map[string]map[string]any{queryToolName: queryOutputSchema, searchToolName: searchOutputSchema} {
		wantJSON, err := json.Marshal(want)
		require.NoError(t, err)
		gotJSON, err := json.Marshal(schemas[name])
		require.NoError(t, err)
		assert.JSONEq(t, string(wantJSON), string(gotJSON), name)
	}
}

func TestStructuredContentMatchesOutputSchemas(t *testing.T) {
	queries := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{
			Columns:        []string{"id", "n", "ratio", "flag", "missing"},
			Rows:           [][]any{{"conv-a", float64(3), 2.5, true, nil}},
			Truncated:      true,
			TruncatedCells: 1,
			IndexPending:   2,
		}, nil
	}}
	result, err := harness(t, queries, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": "SELECT 1"}, currentCall)
	require.NoError(t, err)
	requireMatchesSchema(t, queryOutputSchema, result.StructuredContent)

	empty := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return agent.ConversationQueryResult{Columns: []string{}, Rows: [][]any{}}, nil
	}}
	result, err = harness(t, empty, noRecall).ExecuteTool(t.Context(), queryToolName, map[string]any{"sql": "SELECT 1 WHERE 0"},
		extensiontest.WithCall(extension.CallInfo{CWD: "/work"}))
	require.NoError(t, err)
	requireMatchesSchema(t, queryOutputSchema, result.StructuredContent)

	searches := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		return searchRows(
			[]any{"conv-a", "Deploy", "/srv/app", "2026-12-01 14:03:00", float64(2), float64(40), "user", "tool-result", "bash", "**eu-central-1**", float64(2)},
			[]any{"conv-b", "", nil, "2026-11-20 09:00:00", float64(1), float64(3), "assistant", "text", nil, "**staging**", float64(2)},
		), nil
	}}
	result, err = harness(t, searches, noRecall).ExecuteTool(t.Context(), searchToolName, map[string]any{"query": "staging"}, currentCall)
	require.NoError(t, err)
	requireMatchesSchema(t, searchOutputSchema, result.StructuredContent)

	none := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) { return searchRows(), nil }}
	result, err = harness(t, none, noRecall).ExecuteTool(t.Context(), searchToolName, map[string]any{"query": "nothing"}, currentCall)
	require.NoError(t, err)
	requireMatchesSchema(t, searchOutputSchema, result.StructuredContent)
}
