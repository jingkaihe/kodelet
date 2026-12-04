package controlplane

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/migrations"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
)

func TestQueryConversationEventsReadsOnlyTheEventLog(t *testing.T) {
	basePath := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", basePath)
	require.NoError(t, db.RunMigrations(t.Context(), migrations.All()))
	server, err := NewServer(t.Context(), &ServerConfig{Host: "localhost", CompactRatio: 0.8}, nil)
	require.NoError(t, err)
	defer func() { assert.NoError(t, server.Close()) }()
	assert.FileExists(t, filepath.Join(basePath, "conversation-events.db"))

	record := convtypes.NewConversationRecord("conv-events")
	record.Provider = "anthropic"
	record.CWD = "/workspace/shop"
	record.RawMessages = json.RawMessage(`[
		{"role": "user", "content": [{"type": "text", "text": "Check the deploy region"}]},
		{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_1", "name": "bash", "input": {"command": "cat deploy.yaml"}}]},
		{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": [{"type": "text", "text": "region: needle-7731"}]}]}
	]`)
	require.NoError(t, server.threadStorage.Conversations.Save(t.Context(), record))

	user := &Principal{ID: "user", Roles: []string{string(RoleUser)}}
	post := func(principal *Principal, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/conversations/query", strings.NewReader(body))
		if principal != nil {
			request = request.WithContext(contextWithPrincipal(request.Context(), *principal))
		}
		response := httptest.NewRecorder()
		server.requireRole(RoleUser, server.handleQueryConversationEvents)(response, request)
		return response
	}

	response := post(user, `{"sql": "SELECT conversation_id, entry_index, kind, tool_name, content FROM events WHERE content LIKE '%needle-7731%'", "maxRows": 5}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result convtypes.EventQueryResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
	assert.Equal(t, []string{"conversation_id", "entry_index", "kind", "tool_name", "content"}, result.Columns)
	assert.Equal(t, [][]any{{"conv-events", float64(2), "tool-result", "bash", "region: needle-7731"}}, result.Rows,
		"a save is visible to the next query without waiting for the background sweep")
	assert.Zero(t, result.IndexPending)

	for body, message := range map[string]string{
		`{"sql": "ATTACH DATABASE '` + filepath.Join(basePath, "storage.db") + `' AS main_db"}`: "not ATTACH",
		`{"sql": "SELECT * FROM user_access_tokens"}`:                                           "no such table: user_access_tokens",
		`{"sql": "SELECT 1; DELETE FROM events"}`:                                               "only one statement is allowed",
		`{"sql": "SELECT", "maxRows": 5}`:                                                       "incomplete input",
		`not json`:                                                                              "invalid query request body",
	} {
		response := post(user, body)
		assert.Equal(t, http.StatusBadRequest, response.Code, body)
		assert.Contains(t, response.Body.String(), message, body)
	}

	assert.Equal(t, http.StatusForbidden, post(&Principal{ID: "runner", Roles: []string{string(RoleRunnerAdmin)}}, `{"sql": "SELECT 1"}`).Code)
	assert.Equal(t, http.StatusUnauthorized, post(nil, `{"sql": "SELECT 1"}`).Code)

	// The route must not be shadowed by /conversations/{id} routes.
	var match mux.RouteMatch
	require.True(t, server.router.Match(httptest.NewRequest(http.MethodPost, "/api/conversations/query", nil), &match))
	template, err := match.Route.GetPathTemplate()
	require.NoError(t, err)
	assert.Equal(t, "/api/conversations/query", template)
}

func TestQueryConversationEventsWithoutEventLog(t *testing.T) {
	server := &Server{}
	response := httptest.NewRecorder()
	server.handleQueryConversationEvents(response, httptest.NewRequest(http.MethodPost, "/api/conversations/query", strings.NewReader(`{"sql": "SELECT 1"}`)))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
}
