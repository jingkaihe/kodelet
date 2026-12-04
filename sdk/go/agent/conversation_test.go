package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/sdk/go/internal/jsonrpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func conversationFake(t *testing.T, respond func(f *fakeACP, message jsonrpc.Message)) *fakeACP {
	t.Helper()
	fake := newFakeACP(t)
	fake.meta["conversations"] = map[string]any{"version": 1}
	fake.handle = func(f *fakeACP, message jsonrpc.Message) bool {
		if !strings.HasPrefix(message.Method, "_conversation/") {
			return false
		}
		respond(f, message)
		return true
	}
	return fake
}

func TestGetConversationStatusUsesAShortLivedACPProcess(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{
			"id":         "conv-9",
			"running":    true,
			"usage":      map[string]any{"inputTokens": 12},
			"latestTurn": map[string]any{"id": "turn-1", "status": "running"},
		})
	})
	client := fake.client(ClientOptions{Server: "http://daemon", Runner: "workstation"})
	status, err := client.GetConversationStatus(t.Context(), " conv-9 ")
	require.NoError(t, err)

	assert.Equal(t, []string{"acp", "--server", "http://daemon"}, fake.args, "status does not select a runner")
	request := fake.nextRequest(conversationStatusMethod)
	assert.JSONEq(t, `{"conversationId":"conv-9"}`, string(request.Params))
	assert.Equal(t, "conv-9", status.ID)
	assert.True(t, status.Running)
	assert.Equal(t, 12, status.Usage.InputTokens)
	require.NotNil(t, status.LatestTurn)
	assert.Equal(t, TurnRunning, status.LatestTurn.Status)
	assert.False(t, status.LatestTurn.Terminal())
	select {
	case <-fake.proc.Done():
	default:
		t.Fatal("the ACP process outlived the call")
	}
}

func TestGetConversationStatusReportsMissingConversations(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respondError(message.ID, codeResourceNotFound, "conversation not found")
	})
	_, err := fake.client(ClientOptions{}).GetConversationStatus(t.Context(), "gone")
	require.ErrorIs(t, err, ErrConversationNotFound)
	assert.Contains(t, err.Error(), "gone")
}

func TestConversationMethodsRequireSupport(t *testing.T) {
	fake := newFakeACP(t)
	err := fake.client(ClientOptions{}).StopConversation(t.Context(), "conv-1", StopConversationOptions{})
	require.ErrorIs(t, err, ErrConversationsUnsupported)
}

func TestStopConversationSendsTheTurn(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{})
	})
	require.NoError(t, fake.client(ClientOptions{}).StopConversation(t.Context(), "conv-1", StopConversationOptions{TurnID: "turn-2"}))
	request := fake.nextRequest(conversationStopMethod)
	assert.JSONEq(t, `{"conversationId":"conv-1","turnId":"turn-2"}`, string(request.Params))

	failing := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respondError(message.ID, jsonrpc.CodeServerError, "server unreachable")
	})
	err := failing.client(ClientOptions{}).StopConversation(t.Context(), "conv-1", StopConversationOptions{})
	var rpcErr *RPCError
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, "server unreachable", rpcErr.Message)
}

func TestSearchConversationsSendsOptionsAndDecodesResults(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{
			"conversations": []map[string]any{{
				"id":           "conv-1",
				"title":        "Search design",
				"cwd":          "/srv/project",
				"runnerId":     "runner-a",
				"createdAt":    "2026-09-29T18:23:12Z",
				"updatedAt":    "2026-09-29T18:23:12Z",
				"messageCount": 4,
				"matchCount":   2,
				"matches": []map[string]any{
					{"entryIndex": 1, "role": "user", "kind": "text", "snippet": "add a **search** tool"},
				},
			}},
			"total":         7,
			"searchPending": 1,
		})
	})
	client := fake.client(ClientOptions{Server: "http://daemon", Runner: "workstation"})
	results, err := client.SearchConversations(t.Context(), " search tool ", SearchConversationsOptions{
		CWD:      " /srv/project ",
		RunnerID: "runner-a",
		Limit:    5,
		Offset:   10,
		Matches:  2,
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"acp", "--server", "http://daemon"}, fake.args, "search does not select a runner")
	request := fake.nextRequest(conversationSearchMethod)
	assert.JSONEq(t, `{"query":"search tool","cwd":"/srv/project","runnerId":"runner-a","limit":5,"offset":10,"matches":2}`, string(request.Params))
	assert.Equal(t, 7, results.Total)
	assert.Equal(t, 1, results.SearchPending)
	require.Len(t, results.Conversations, 1)
	found := results.Conversations[0]
	assert.Equal(t, "Search design", found.Title)
	assert.Equal(t, "runner-a", found.RunnerID)
	assert.Equal(t, time.Date(2026, 9, 29, 18, 23, 12, 0, time.UTC), found.UpdatedAt.UTC())
	assert.Equal(t, []ConversationSearchMatch{{EntryIndex: 1, Role: "user", Kind: "text", Snippet: "add a **search** tool"}}, found.Matches)

	_, err = client.SearchConversations(t.Context(), " ", SearchConversationsOptions{})
	require.EqualError(t, err, "search query is required")
}

func TestSearchConversationsSendsOnlyTheQueryByDefault(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{"conversations": []any{}, "total": 0, "searchPending": 0})
	})
	results, err := fake.client(ClientOptions{}).SearchConversations(t.Context(), "fts5", SearchConversationsOptions{})
	require.NoError(t, err)
	assert.Empty(t, results.Conversations)
	assert.JSONEq(t, `{"query":"fts5"}`, string(fake.nextRequest(conversationSearchMethod).Params))

	malformed := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{"total": 0})
	})
	_, err = malformed.client(ClientOptions{}).SearchConversations(t.Context(), "fts5", SearchConversationsOptions{})
	require.EqualError(t, err, "invalid _conversation/search response from kodelet acp")
}

func TestGetConversationReturnsTheRequestedFormat(t *testing.T) {
	markdown := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{
			"id":        "conv-1",
			"title":     "Markdown export",
			"createdAt": "2026-01-23T10:00:00Z",
			"updatedAt": "2026-01-23T10:30:00Z",
			"markdown":  "# Conversation\n",
		})
	})
	conversation, err := markdown.client(ClientOptions{Server: "http://daemon", Runner: "workstation"}).
		GetConversation(t.Context(), " conv-1 ", GetConversationOptions{TruncateToolResults: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"acp", "--server", "http://daemon"}, markdown.args)
	assert.JSONEq(t, `{"conversationId":"conv-1","format":"markdown","truncateToolResults":true}`, string(markdown.nextRequest(conversationGetMethod).Params))
	assert.Equal(t, "Markdown export", conversation.Title)
	assert.Equal(t, "# Conversation\n", conversation.Markdown)
	assert.Nil(t, conversation.Messages)

	messages := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{
			"id":       "conv-1",
			"title":    "Markdown export",
			"messages": []map[string]any{{"role": "user", "content": "hello"}},
		})
	})
	conversation, err = messages.client(ClientOptions{}).GetConversation(t.Context(), "conv-1", GetConversationOptions{Format: ConversationMessages})
	require.NoError(t, err)
	assert.JSONEq(t, `{"conversationId":"conv-1","format":"messages"}`, string(messages.nextRequest(conversationGetMethod).Params))
	assert.Equal(t, []ConversationMessage{{Role: "user", Content: "hello"}}, conversation.Messages)

	_, err = NewClient(ClientOptions{}).GetConversation(t.Context(), "conv-1", GetConversationOptions{Format: "html"})
	require.EqualError(t, err, "conversation format must be markdown or messages")
	_, err = NewClient(ClientOptions{}).GetConversation(t.Context(), " ", GetConversationOptions{})
	require.EqualError(t, err, "conversation ID is required")
}

func TestGetConversationRejectsMissingConversationsAndTranscripts(t *testing.T) {
	missing := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respondError(message.ID, codeResourceNotFound, "conversation not found")
	})
	_, err := missing.client(ClientOptions{}).GetConversation(t.Context(), "gone", GetConversationOptions{})
	require.ErrorIs(t, err, ErrConversationNotFound)
	assert.Contains(t, err.Error(), "gone")

	noTranscript := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{"id": "conv-1", "markdown": "# Conversation\n"})
	})
	_, err = noTranscript.client(ClientOptions{}).GetConversation(t.Context(), "conv-1", GetConversationOptions{Format: ConversationMessages})
	require.EqualError(t, err, "invalid _conversation/get response from kodelet acp")
}

func TestQueryConversationsSendsSQLAndDecodesRows(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respond(message.ID, map[string]any{
			"columns":        []string{"conversation_id", "entry_index", "content"},
			"rows":           []any{[]any{"conv-1", 6, "region: eu-central-1"}, []any{"conv-2", int64(9007199254740993), 2.5}},
			"truncated":      true,
			"truncatedCells": 1,
			"indexPending":   2,
			"elapsedMs":      4,
		})
	})
	fake.meta["conversations"] = map[string]any{"version": 1, "query": true}
	client := fake.client(ClientOptions{Server: "http://daemon", Runner: "workstation"})
	result, err := client.QueryConversations(t.Context(), " SELECT conversation_id, entry_index, content FROM events ", QueryConversationsOptions{MaxRows: 2, MaxCellChars: 50})
	require.NoError(t, err)

	assert.Equal(t, []string{"acp", "--server", "http://daemon"}, fake.args, "queries do not select a runner")
	request := fake.nextRequest(conversationQueryMethod)
	assert.JSONEq(t, `{"sql":"SELECT conversation_id, entry_index, content FROM events","maxRows":2,"maxCellChars":50}`, string(request.Params))
	assert.Equal(t, ConversationQueryResult{
		Columns:        []string{"conversation_id", "entry_index", "content"},
		Rows:           [][]any{{"conv-1", int64(6), "region: eu-central-1"}, {"conv-2", int64(9007199254740993), 2.5}},
		Truncated:      true,
		TruncatedCells: 1,
		IndexPending:   2,
		ElapsedMs:      4,
	}, result)

	_, err = client.QueryConversations(t.Context(), " ", QueryConversationsOptions{})
	require.EqualError(t, err, "sql is required")
}

func TestQueryConversationsReportsRejectedQueries(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		f.respondError(message.ID, jsonrpc.CodeInvalidParams, "SQL logic error: no such column: nope (1)")
	})
	fake.meta["conversations"] = map[string]any{"version": 1, "query": true}
	_, err := fake.client(ClientOptions{}).QueryConversations(t.Context(), "SELECT nope", QueryConversationsOptions{})
	var rpcErr *RPCError
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, "SQL logic error: no such column: nope (1)", rpcErr.Message)
}

func TestQueryConversationsRequiresTheQueryFlag(t *testing.T) {
	fake := conversationFake(t, func(f *fakeACP, message jsonrpc.Message) {
		t.Errorf("unexpected request %s", message.Method)
	})
	_, err := fake.client(ClientOptions{}).QueryConversations(t.Context(), "SELECT 1", QueryConversationsOptions{})
	require.ErrorIs(t, err, ErrConversationQueryUnsupported, "version 1 without the query flag predates queries")
}
