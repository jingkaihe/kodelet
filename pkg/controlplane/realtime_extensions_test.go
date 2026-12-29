package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A saved conversation needs its page's tools, which a real connection attaches.
func TestRealtimeUsesOnlyTheCallersSessionExtensions(t *testing.T) {
	f := newConversationMoveFixture(t)
	session := &testRealtimeSession{
		events:  make(chan llmtypes.RealtimeEvent, 16),
		results: make(chan string, 16),
	}
	provider := &testRealtimeProvider{session: session}
	f.server.realtime = provider
	runnerID := registerSessionRunner(t, f.server, "page-runner", newRunnerAPITestLink()).RunnerID
	record := convtypes.NewConversationRecord("spoken")
	record.CWD = "/workspace"
	record.Metadata["session_extension_ids"] = []string{"inline-1"}
	f.save(t, record)
	f.move(t, record.ID, chat.ConversationMoveRequest{RunnerID: runnerID})
	relay, err := f.client.AttachSessionExtensions(t.Context(), record.ID, runnerID, []string{"inline-1"},
		func(context.Context, protocol.ExtensionFrame) error { return nil })
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })
	f.server.sessionExtensionsMu.Lock()
	attachment := f.server.sessionExtensions[relay.Attachment().ID]
	f.server.sessionExtensionsMu.Unlock()
	require.NotNil(t, attachment)

	start := func(mutate func(*Principal, *string, *chat.ChatRequest)) *httptest.ResponseRecorder {
		principal := Principal{ID: attachment.principalID, CredentialID: attachment.credentialID, SessionID: attachment.webSessionID}
		clientID := attachment.clientID
		request := chat.ChatRequest{ConversationID: record.ID, RunnerID: runnerID, SessionExtensionsID: attachment.descriptor.ID}
		if mutate != nil {
			mutate(&principal, &clientID, &request)
		}
		body, err := json.Marshal(map[string]any{"offer": "sdp", "chat": request, "persona": "You are Ada."})
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, "/api/realtime", strings.NewReader(string(body)))
		r.Header.Set(chat.ClientIDHeader, clientID)
		w := httptest.NewRecorder()
		f.server.handleRealtime(w, r.WithContext(contextWithPrincipal(t.Context(), principal)))
		return w
	}
	for name, mutate := range map[string]func(*Principal, *string, *chat.ChatRequest){
		"another user":                      func(p *Principal, _ *string, _ *chat.ChatRequest) { p.ID = "other" },
		"another credential":                func(p *Principal, _ *string, _ *chat.ChatRequest) { p.CredentialID = "other" },
		"another login":                     func(p *Principal, _ *string, _ *chat.ChatRequest) { p.SessionID = "other" },
		"another page":                      func(_ *Principal, id *string, _ *chat.ChatRequest) { *id = "other" },
		"another conversation":              func(_ *Principal, _ *string, r *chat.ChatRequest) { r.ConversationID = "other" },
		"another runner":                    func(_ *Principal, _ *string, r *chat.ChatRequest) { r.RunnerID = "other" },
		"an invented ID":                    func(_ *Principal, _ *string, r *chat.ChatRequest) { r.SessionExtensionsID = "other" },
		"without the tools that are needed": func(_ *Principal, _ *string, r *chat.ChatRequest) { r.SessionExtensionsID = "" },
		"a child conversation":              func(_ *Principal, _ *string, r *chat.ChatRequest) { r.ParentConversationID = "other" },
	} {
		response := start(mutate)
		assert.GreaterOrEqual(t, response.Code, http.StatusBadRequest, name)
		assert.Empty(t, provider.offer.SDP, "%s must not reach the provider", name)
		assert.NoError(t, attachment.ctx.Err(), "%s must not disturb the owner's tools", name)
	}

	turnCtx := make(chan context.Context, 1)
	f.server.chatRunner = &mockChatRunner{runFunc: func(ctx context.Context, req ChatRequest, sink ChatEventSink) (string, error) {
		// Every turn checks for the verified connection, not only its ID.
		if _, err := f.server.sessionExtensionEnvironmentOption(ctx, req, record.ID, runnerID); err != nil {
			return req.ConversationID, err
		}
		if req.Message == "wait" {
			turnCtx <- ctx
			<-ctx.Done()
			return req.ConversationID, ctx.Err()
		}
		result := "three chats"
		return req.ConversationID, sink.Send(chat.ChatEvent{Kind: "result", Result: &result})
	}}
	watcher := newSubscriberEventSink()
	watcher.ctx, watcher.ownerID, watcher.clientID = t.Context(), attachment.principalID, attachment.clientID
	f.server.registerChatSubscriber(record.ID, watcher)
	response := start(nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.True(t, strings.HasPrefix(provider.offer.Instructions, "You are Ada."))
	var call *realtimeCall
	f.server.realtimeMu.Lock()
	for _, call = range f.server.realtimeCalls {
	}
	f.server.realtimeMu.Unlock()
	require.NotNil(t, call)

	session.events <- llmtypes.RealtimeEvent{Kind: "delegate", HandoffID: "one", Text: "count"}
	select {
	case result := <-session.results:
		assert.Equal(t, "three chats", result)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the delegated turn did not finish")
	}
	session.events <- llmtypes.RealtimeEvent{Kind: "delegate", HandoffID: "two", Text: "wait"}
	running := <-turnCtx
	require.NoError(t, relay.Close())
	require.Eventually(t, func() bool { return running.Err() != nil && session.closed.Load() }, 5*time.Second, time.Millisecond,
		"the call and its turn must end with the tools")
	call.work.Wait()
	var explanation string
	call.pump(t.Context(), time.Hour, func(event *realtimeEvent) error {
		if event.Kind == "error" {
			explanation = event.Text
		}
		return nil
	})
	assert.Contains(t, explanation, "tools disconnected")
	assert.Equal(t, http.StatusForbidden, start(nil).Code, "a closed connection cannot be used again")
}

func TestRealtimePersonaReplacesOnlyTheIntroduction(t *testing.T) {
	s, _ := realtimeTestServer(t)
	_, rules, _ := strings.Cut(s.realtimeInstructions(t.Context(), "saved", nil, ""), "\n\n")
	instructions := s.realtimeInstructions(t.Context(), "saved", nil, "You are Ada.")
	assert.True(t, strings.HasPrefix(instructions, "You are Ada.\n\nThe rules below always apply"))
	assert.True(t, strings.HasSuffix(instructions, rules))
	assert.NotContains(t, instructions, "You are Kodelet")
	longest := s.realtimeInstructions(t.Context(), "saved", &convtypes.Session{Instructions: strings.Repeat("x", 8192)},
		strings.Repeat("x", maxRealtimePersona))
	assert.LessOrEqual(t, len(longest)+maxRealtimeHistory+1, 8192*4, "Codex accepts 8,192 tokens, estimated at 4 bytes each")

	body := `{"offer":"sdp","persona":"` + strings.Repeat("x", maxRealtimePersona+1) + `","chat":{"conversationId":"saved"}}`
	w := httptest.NewRecorder()
	s.handleRealtime(w, realtimeRequest(t, http.MethodPost, "/api/realtime", body, "browser"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
