package conversations

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEventQueryResponseKeepsIntegersExact(t *testing.T) {
	payload := `{"columns": ["big", "half", "text", "missing"], "rows": [[9007199254740993, 2.5, "x", null]],
		"truncated": true, "truncatedCells": 1, "indexPending": 2, "elapsedMs": 4}`
	var response EventQueryResponse
	require.NoError(t, json.Unmarshal([]byte(payload), &response))
	assert.Equal(t, EventQueryResponse{
		Columns:        []string{"big", "half", "text", "missing"},
		Rows:           [][]any{{int64(9007199254740993), 2.5, "x", nil}},
		Truncated:      true,
		TruncatedCells: 1,
		IndexPending:   2,
		ElapsedMs:      4,
	}, response)

	encoded, err := json.Marshal(response)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `[[9007199254740993,2.5,"x",null]]`, "forwarding keeps the value")
}
