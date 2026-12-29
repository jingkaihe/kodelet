package controlplane

import (
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpokenConversationTitle(t *testing.T) {
	f := newAgentFixture(t, nil)
	request := chat.ChatRequest{ConversationID: "call"}
	require.NoError(t, f.server.createRealtimeConversation(t.Context(), &request))
	assertTitle := func(expected string) {
		t.Helper()
		list, err := f.client.ListConversations(t.Context(), 10)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, expected, list[0].Summary)
	}
	for _, line := range []struct{ said, title string }{
		{"Hello, can you hear me", "Hello, can you hear me"},
		{"I have been thinking about the garden party", "I have been thinking about the garden party"},
		{"And also about what we could cook for the guests", "I have been thinking about the garden party"},
	} {
		_, _, err := f.server.saveRealtimeTranscript(t.Context(), "call", realtimeEvent{ID: line.said, Role: "user", Text: line.said})
		require.NoError(t, err)
		assertTitle(line.title)
	}
	opened := httptest.NewRecorder()
	f.server.handleGetConversation(opened, mux.SetURLVars(httptest.NewRequest("GET", "/", nil), map[string]string{"id": "call"}))
	assert.Contains(t, opened.Body.String(), `"summary":"I have been thinking about the garden party"`)

	f.run(chat.ChatRequest{ConversationID: "call"})
	assertTitle("Work.")
}
