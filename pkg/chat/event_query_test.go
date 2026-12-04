package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

func TestClientQueryConversationEventsPostsSQL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/base/api/conversations/query", r.URL.Path)
		assert.Equal(t, "Bearer client-token", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var request convtypes.EventQueryRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		w.Header().Set("Content-Type", "application/json")
		if request.SQL == "SELECT nope" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"SQL logic error: no such column: nope (1)","status":400,"success":false}`))
			return
		}
		assert.Equal(t, convtypes.EventQueryRequest{SQL: "SELECT 1 AS n", MaxRows: 5, MaxCellChars: 10}, request)
		_, _ = w.Write([]byte(`{"columns":["n","big"],"rows":[[1,9007199254740993]],"truncated":false,"truncatedCells":0,"indexPending":1,"elapsedMs":2}`))
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL+"/base", "client-token", "")
	require.NoError(t, err)

	result, err := client.QueryConversationEvents(t.Context(), convtypes.EventQueryRequest{SQL: "SELECT 1 AS n", MaxRows: 5, MaxCellChars: 10})
	require.NoError(t, err)
	assert.Equal(t, convtypes.EventQueryResponse{
		Columns: []string{"n", "big"}, Rows: [][]any{{int64(1), int64(9007199254740993)}}, IndexPending: 1, ElapsedMs: 2,
	}, result, "integers beyond 2^53 stay exact")

	_, err = client.QueryConversationEvents(t.Context(), convtypes.EventQueryRequest{SQL: "SELECT nope"})
	var httpErr *ControlPlaneHTTPError
	require.True(t, errors.As(err, &httpErr))
	assert.Equal(t, http.StatusBadRequest, httpErr.StatusCode)
	assert.Equal(t, "SQL logic error: no such column: nope (1)", httpErr.Message)
}
