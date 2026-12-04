package acp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/acp/acptypes"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func conversationRequester(t *testing.T, client *fakeRemoteChatClient) func(method, params string) map[string]any {
	t.Helper()
	output := new(bytes.Buffer)
	server := newRemoteACPTestServer(t, "", client, output)
	return func(method, params string) map[string]any {
		t.Helper()
		require.NoError(t, server.handleRequest(mustJSONRawMessage(t, acptypes.Request{
			JSONRPC: "2.0", ID: json.RawMessage("7"), Method: method, Params: json.RawMessage(params),
		})))
		return readJSONRPCMessage(t, output)
	}
}

func rpcResultJSON(t *testing.T, response map[string]any) string {
	t.Helper()
	require.Nil(t, response["error"])
	data, err := json.Marshal(response["result"])
	require.NoError(t, err)
	return string(data)
}

func TestConversationMethodsUseTheServerWithoutASession(t *testing.T) {
	var stops []string
	request := conversationRequester(t, &fakeRemoteChatClient{
		status: func(id string) (chat.ConversationStatus, error) {
			if id != "known" {
				return chat.ConversationStatus{}, errors.Wrapf(convtypes.ErrConversationNotFound, "%s", id)
			}
			return chat.ConversationStatus{ID: id, Running: true}, nil
		},
		stopTurn: func(id, turnID string) { stops = append(stops, id+"/"+turnID) },
	})

	init := request("initialize", `{"protocolVersion":1}`)
	meta := init["result"].(map[string]any)["_meta"].(map[string]any)
	assert.Equal(t, map[string]any{"version": float64(1), "query": true}, meta["conversations"],
		"SDKs require version 1 exactly, so the query method is an added flag")
	response := request("_conversation/status", `{"conversationId":" known "}`)
	status := response["result"].(map[string]any)
	assert.Equal(t, "known", status["id"])
	assert.Equal(t, true, status["running"])

	assertRPCErrorCode(t, request("_conversation/status", `{"conversationId":"missing"}`), acptypes.ErrCodeResourceNotFound)
	assertRPCErrorCode(t, request("_conversation/status", `{}`), acptypes.ErrCodeInvalidParams)

	response = request("_conversation/stop", `{"conversationId":"known","turnId":"turn-1"}`)
	assert.Equal(t, map[string]any{}, response["result"])
	request("_conversation/stop", `{"conversationId":"known"}`)
	assert.Equal(t, []string{"known/turn-1", "known/"}, stops)
}

func TestConversationSearchRanksByRelevance(t *testing.T) {
	var queries []conversations.ListConversationsRequest
	updated := time.Date(2026, 9, 29, 18, 23, 12, 0, time.UTC)
	request := conversationRequester(t, &fakeRemoteChatClient{
		query: func(options conversations.ListConversationsRequest) (conversations.ListConversationsResponse, error) {
			queries = append(queries, options)
			return conversations.ListConversationsResponse{
				Conversations: []convtypes.ConversationSummary{
					{
						ID:           "named",
						CWD:          "/srv/project",
						MessageCount: 4,
						CreatedAt:    updated,
						UpdatedAt:    updated,
						Metadata: map[string]any{
							conversations.ConversationNameMetadataKey: "Search design",
							convtypes.RunnerIDMetadataKey:             "runner-a",
						},
						Search: &convtypes.ConversationSearchResult{MatchCount: 2, Matches: []convtypes.SearchMatch{
							{EntryIndex: 1, Role: "user", Kind: convtypes.SearchEntryKindText, Snippet: "add a **search** tool"},
						}},
					},
					{ID: "unnamed", FirstMessage: "first\nmessage", CreatedAt: updated, UpdatedAt: updated},
				},
				Total:         7,
				SearchPending: 1,
			}, nil
		},
	})

	response := request("_conversation/search", `{"query":" search tool ","cwd":" /srv/project "}`)
	assert.JSONEq(t, `{
		"conversations": [
			{
				"id": "named", "title": "Search design", "cwd": "/srv/project", "runnerId": "runner-a",
				"createdAt": "2026-09-29T18:23:12Z", "updatedAt": "2026-09-29T18:23:12Z",
				"messageCount": 4, "matchCount": 2,
				"matches": [{"entryIndex": 1, "role": "user", "kind": "text", "snippet": "add a **search** tool"}]
			},
			{
				"id": "unnamed", "title": "first message",
				"createdAt": "2026-09-29T18:23:12Z", "updatedAt": "2026-09-29T18:23:12Z",
				"messageCount": 0, "matchCount": 0, "matches": []
			}
		],
		"total": 7,
		"searchPending": 1
	}`, rpcResultJSON(t, response))

	rpcResultJSON(t, request("_conversation/search", `{"query":"fts5","runnerId":"runner-a","limit":5,"offset":10,"matches":10}`))
	assert.Equal(t, []conversations.ListConversationsRequest{
		{SearchTerm: "search tool", SearchMatches: 3, CWD: "/srv/project", Limit: 10, SortBy: "relevance", SortOrder: "desc"},
		{SearchTerm: "fts5", SearchMatches: 10, RunnerID: "runner-a", Limit: 5, Offset: 10, SortBy: "relevance", SortOrder: "desc"},
	}, queries)

	for _, params := range []string{
		`{"query":" "}`,
		`{"query":"x","limit":101}`,
		`{"query":"x","limit":-1}`,
		`{"query":"x","offset":-1}`,
		`{"query":"x","matches":11}`,
	} {
		assertRPCErrorCode(t, request("_conversation/search", params), acptypes.ErrCodeInvalidParams)
	}
	assert.Len(t, queries, 2, "invalid searches never reach the server")
}

func TestConversationQueryForwardsReadOnlySQL(t *testing.T) {
	var queries []convtypes.EventQueryRequest
	request := conversationRequester(t, &fakeRemoteChatClient{
		events: func(query convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
			queries = append(queries, query)
			switch query.SQL {
			case "SELECT nope":
				return convtypes.EventQueryResponse{}, &chat.ControlPlaneHTTPError{StatusCode: http.StatusBadRequest, Message: "no such column: nope"}
			case "SELECT broken":
				return convtypes.EventQueryResponse{}, &chat.ControlPlaneHTTPError{StatusCode: http.StatusInternalServerError, Message: "disk I/O error"}
			case "SELECT nothing":
				return convtypes.EventQueryResponse{}, nil
			}
			return convtypes.EventQueryResponse{Columns: []string{"n"}, Rows: [][]any{{float64(1)}}, IndexPending: 2, ElapsedMs: 3}, nil
		},
	})

	response := request("_conversation/query", `{"sql":" SELECT 1 AS n ","maxRows":5,"maxCellChars":20}`)
	assert.JSONEq(t, `{"columns":["n"],"rows":[[1]],"truncated":false,"truncatedCells":0,"indexPending":2,"elapsedMs":3}`, rpcResultJSON(t, response))
	assert.JSONEq(t, `{"columns":[],"rows":[],"truncated":false,"truncatedCells":0,"indexPending":0,"elapsedMs":0}`,
		rpcResultJSON(t, request("_conversation/query", `{"sql":"SELECT nothing"}`)), "empty results keep JSON arrays")

	rejected := request("_conversation/query", `{"sql":"SELECT nope"}`)
	assertRPCErrorCode(t, rejected, acptypes.ErrCodeInvalidParams)
	assert.Equal(t, "no such column: nope", rejected["error"].(map[string]any)["message"], "the agent sees the daemon's reason")
	assertRPCErrorCode(t, request("_conversation/query", `{"sql":"SELECT broken"}`), acptypes.ErrCodeInternalError)

	for _, params := range []string{
		`{"sql":"  "}`,
		`{"sql":"SELECT 1","maxRows":1001}`,
		`{"sql":"SELECT 1","maxCellChars":-1}`,
	} {
		assertRPCErrorCode(t, request("_conversation/query", params), acptypes.ErrCodeInvalidParams)
	}
	assert.Equal(t, []convtypes.EventQueryRequest{
		{SQL: "SELECT 1 AS n", MaxRows: 5, MaxCellChars: 20},
		{SQL: "SELECT nothing"},
		{SQL: "SELECT nope"},
		{SQL: "SELECT broken"},
	}, queries, "invalid params never reach the server")
}

func TestConversationGetRendersTheSavedTranscript(t *testing.T) {
	created := time.Date(2026, 1, 23, 10, 0, 0, 0, time.UTC)
	record := convtypes.ConversationRecord{
		ID:       "conv-md",
		CWD:      "/srv/project",
		Provider: "openai",
		Metadata: map[string]any{
			"api_mode": "responses",
			conversations.ConversationNameMetadataKey: "Markdown export",
			convtypes.RunnerIDMetadataKey:             "runner-a",
		},
		CreatedAt:   created,
		UpdatedAt:   created.Add(30 * time.Minute),
		RawMessages: json.RawMessage(`[{"type":"message","role":"user","content":"hello"}]`),
	}
	empty := record
	empty.ID = "empty"
	empty.RawMessages = json.RawMessage(`[]`)
	request := conversationRequester(t, &fakeRemoteChatClient{
		record: func(id string) (convtypes.ConversationRecord, error) {
			switch id {
			case record.ID:
				return record, nil
			case empty.ID:
				return empty, nil
			case "gone":
				return convtypes.ConversationRecord{}, &chat.ControlPlaneHTTPError{StatusCode: http.StatusNotFound, Message: "conversation not found"}
			}
			return convtypes.ConversationRecord{}, errors.New("server unreachable")
		},
	})

	markdown := conversations.RenderHeaderMarkdown(record) + "\n## Messages\n\n### User\n\nhello\n"
	expected, err := json.Marshal(map[string]any{
		"id": "conv-md", "title": "Markdown export", "cwd": "/srv/project", "runnerId": "runner-a",
		"createdAt": "2026-01-23T10:00:00Z", "updatedAt": "2026-01-23T10:30:00Z",
		"markdown": markdown,
	})
	require.NoError(t, err)
	assert.JSONEq(t, string(expected), rpcResultJSON(t, request("_conversation/get", `{"conversationId":" conv-md "}`)))

	assert.JSONEq(t, `{
		"id": "conv-md", "title": "Markdown export", "cwd": "/srv/project", "runnerId": "runner-a",
		"createdAt": "2026-01-23T10:00:00Z", "updatedAt": "2026-01-23T10:30:00Z",
		"messages": [{"role": "user", "content": "hello"}]
	}`, rpcResultJSON(t, request("_conversation/get", `{"conversationId":"conv-md","format":"messages"}`)))
	result := request("_conversation/get", `{"conversationId":"empty","format":"messages"}`)["result"].(map[string]any)
	assert.Equal(t, []any{}, result["messages"], "an empty transcript still returns its messages")

	assertRPCErrorCode(t, request("_conversation/get", `{"conversationId":"gone"}`), acptypes.ErrCodeResourceNotFound)
	failed := request("_conversation/get", `{"conversationId":"broken"}`)
	assertRPCErrorCode(t, failed, acptypes.ErrCodeInternalError)
	assert.Equal(t, "server unreachable", failed["error"].(map[string]any)["message"])
	assertRPCErrorCode(t, request("_conversation/get", `{"conversationId":" "}`), acptypes.ErrCodeInvalidParams)
	assertRPCErrorCode(t, request("_conversation/get", `{"conversationId":"conv-md","format":"html"}`), acptypes.ErrCodeInvalidParams)
}
