package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/acp/acptypes"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticRemoteChatProvider struct {
	client   RemoteChatClient
	runnerID string
	err      error
}

type blockingRemoteChatProvider struct{}

func (blockingRemoteChatProvider) WaitForRemoteChat(ctx context.Context) (RemoteChatClient, string, error) {
	<-ctx.Done()
	return nil, "", ctx.Err()
}

type switchableRemoteChatProvider struct {
	mu       sync.Mutex
	client   RemoteChatClient
	runnerID string
	blocked  bool
}

func (p *switchableRemoteChatProvider) WaitForRemoteChat(ctx context.Context) (RemoteChatClient, string, error) {
	p.mu.Lock()
	blocked := p.blocked
	client := p.client
	runnerID := p.runnerID
	p.mu.Unlock()
	if blocked {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	return client, runnerID, nil
}

func (p *switchableRemoteChatProvider) setBlocked(blocked bool) {
	p.mu.Lock()
	p.blocked = blocked
	p.mu.Unlock()
}

func (p staticRemoteChatProvider) WaitForRemoteChat(context.Context) (RemoteChatClient, string, error) {
	return p.client, p.runnerID, p.err
}

type fakeRemoteChatClient struct {
	mu sync.Mutex

	history  chat.ConversationHistory
	run      func(context.Context, chat.ChatRequest, chat.ChatEventSink) (string, error)
	stop     func(string)
	stopTurn func(string, string)
	stopErr  error
	status   func(string) (chat.ConversationStatus, error)
	query    func(conversations.ListConversationsRequest) (conversations.ListConversationsResponse, error)
	record   func(string) (convtypes.ConversationRecord, error)
	events   func(convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error)
	requests []chat.ChatRequest
	stopped  []string
	steered  []string
	discover func(chat.WorkspaceTarget) (protocol.WorkspaceDiscoverResult, error)
	targets  []chat.WorkspaceTarget
	settings chat.ControlPlaneChatSettings

	bootstrapCalls int

	steerStarted   chan struct{}
	steerRelease   chan struct{}
	steerCancelled bool
}

func (c *fakeRemoteChatClient) ChatSettingsBootstrap(_ context.Context) (chat.ControlPlaneChatSettings, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bootstrapCalls++
	return c.settings, nil
}

func (c *fakeRemoteChatClient) ChatSettings(_ context.Context, _ string) (chat.ControlPlaneChatSettings, error) {
	return c.settings, nil
}

func (c *fakeRemoteChatClient) DiscoverWorkspace(_ context.Context, target chat.WorkspaceTarget) (protocol.WorkspaceDiscoverResult, error) {
	c.mu.Lock()
	c.targets = append(c.targets, target)
	c.mu.Unlock()
	if c.discover != nil {
		return c.discover(target)
	}
	if target.ConversationID != "" && c.history.ID != "" {
		return protocol.WorkspaceDiscoverResult{CWD: c.history.CWD, EnvironmentProfile: c.history.EnvironmentProfile}, nil
	}
	cwd := target.CWD
	if cwd == "" {
		cwd = "/runner/default"
	}
	return protocol.WorkspaceDiscoverResult{CWD: cwd, EnvironmentProfile: target.EnvironmentProfile}, nil
}

func (c *fakeRemoteChatClient) Run(ctx context.Context, request chat.ChatRequest, sink chat.ChatEventSink) (string, error) {
	c.mu.Lock()
	c.requests = append(c.requests, request)
	c.mu.Unlock()
	if c.run != nil {
		return c.run(ctx, request, sink)
	}
	return request.ConversationID, nil
}

func (c *fakeRemoteChatClient) GetConversationStatus(_ context.Context, conversationID string) (chat.ConversationStatus, error) {
	if c.status == nil {
		return chat.ConversationStatus{}, convtypes.ErrConversationNotFound
	}
	return c.status(conversationID)
}

func (c *fakeRemoteChatClient) QueryConversations(_ context.Context, options conversations.ListConversationsRequest) (conversations.ListConversationsResponse, error) {
	if c.query == nil {
		return conversations.ListConversationsResponse{}, nil
	}
	return c.query(options)
}

func (c *fakeRemoteChatClient) QueryConversationEvents(_ context.Context, query convtypes.EventQueryRequest) (convtypes.EventQueryResponse, error) {
	if c.events == nil {
		return convtypes.EventQueryResponse{}, errors.New("event queries are not configured")
	}
	return c.events(query)
}

func (c *fakeRemoteChatClient) LoadConversationRecord(_ context.Context, conversationID string) (convtypes.ConversationRecord, error) {
	if c.record == nil {
		return convtypes.ConversationRecord{}, convtypes.ErrConversationNotFound
	}
	return c.record(conversationID)
}

func (c *fakeRemoteChatClient) ListConversations(context.Context, int) ([]convtypes.ConversationSummary, error) {
	return nil, nil
}

func (c *fakeRemoteChatClient) LoadConversation(context.Context, string) (chat.ConversationHistory, error) {
	return c.history, nil
}

func (c *fakeRemoteChatClient) SteerConversation(ctx context.Context, conversationID, message string, _ []string) (bool, error) {
	c.mu.Lock()
	started := c.steerStarted
	release := c.steerRelease
	if started != nil {
		close(started)
		c.steerStarted = nil
	}
	c.mu.Unlock()
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			c.mu.Lock()
			c.steerCancelled = true
			c.mu.Unlock()
			return false, ctx.Err()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.steered = append(c.steered, conversationID+":"+message)
	return len(c.steered) > 1, nil
}

func (c *fakeRemoteChatClient) StopConversation(_ context.Context, conversationID string) error {
	return c.StopConversationTurn(context.Background(), conversationID, "")
}

func (c *fakeRemoteChatClient) StopConversationTurn(_ context.Context, conversationID, turnID string) error {
	if c.stopErr != nil {
		return c.stopErr
	}
	if c.stopTurn != nil {
		c.stopTurn(conversationID, turnID)
		return nil
	}
	if c.stop != nil {
		c.stop(conversationID)
		return nil
	}
	c.mu.Lock()
	c.stopped = append(c.stopped, conversationID)
	c.mu.Unlock()
	return nil
}

func (c *fakeRemoteChatClient) recordedRequests() []chat.ChatRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]chat.ChatRequest(nil), c.requests...)
}

func TestRemoteACPSessionSteering(t *testing.T) {
	client := &fakeRemoteChatClient{}
	output := bytes.NewBuffer(nil)
	server := newRemoteACPTestServer(t, t.TempDir(), client, output)
	server.initialized.Store(true)
	sessionID := acptypes.SessionID("remote-steer")
	server.remoteSessions.mu.Lock()
	server.remoteSessions.sessions[sessionID] = &remoteSession{id: sessionID, started: true, active: true}
	server.remoteSessions.mu.Unlock()
	server.activePrompts[sessionID] = &activePrompt{cancel: func() {}, remoteClient: client, remoteStarted: true, steerable: true}

	require.NoError(t, server.handleSessionSteering(&acptypes.Request{
		ID:     json.RawMessage(`1`),
		Params: mustJSONRawMessage(t, sessionSteeringRequest(sessionID, "focus")),
	}))
	message := readJSONRPCMessage(t, output)
	assert.Equal(t, map[string]any{"outcome": "injected"}, message["result"])

	client.mu.Lock()
	defer client.mu.Unlock()
	assert.Equal(t, []string{"remote-steer:focus"}, client.steered)
}

func TestRemoteACPSessionSteeringFinishesBeforePromptCloses(t *testing.T) {
	steerStarted := make(chan struct{})
	steerRelease := make(chan struct{})
	client := &fakeRemoteChatClient{
		steerStarted: steerStarted,
		steerRelease: steerRelease,
	}
	output := bytes.NewBuffer(nil)
	server := newRemoteACPTestServer(t, t.TempDir(), client, output)
	sessionID := acptypes.SessionID("remote-steer-race")
	server.remoteSessions.mu.Lock()
	server.remoteSessions.sessions[sessionID] = &remoteSession{id: sessionID, started: true, active: true}
	server.remoteSessions.mu.Unlock()
	promptCtx, promptCancel := context.WithCancel(t.Context())
	prompt := &activePrompt{
		ctx:           promptCtx,
		cancel:        promptCancel,
		remoteClient:  client,
		remoteStarted: true,
		steerable:     true,
	}
	server.activePrompts[sessionID] = prompt
	params := mustJSONRawMessage(t, sessionSteeringRequest(sessionID, "focus"))

	steerDone := make(chan error, 1)
	go func() {
		steerDone <- server.handleSessionSteering(&acptypes.Request{
			ID:     json.RawMessage(`1`),
			Params: params,
		})
	}()
	<-steerStarted

	closeDone := make(chan struct{})
	go func() {
		server.closePromptSteering(prompt)
		close(closeDone)
	}()
	select {
	case <-closeDone:
		t.Fatal("prompt steering closed before the admitted request completed")
	case <-time.After(20 * time.Millisecond):
	}

	close(steerRelease)
	require.NoError(t, <-steerDone)
	<-closeDone
	assert.Equal(t, map[string]any{"outcome": "injected"}, readJSONRPCMessage(t, output)["result"])
	client.mu.Lock()
	defer client.mu.Unlock()
	assert.False(t, client.steerCancelled)
}

func newRemoteACPTestServer(t *testing.T, _ string, client RemoteChatClient, output *bytes.Buffer) *Server {
	t.Helper()
	server := NewServer(
		WithInput(bytes.NewBuffer(nil)),
		WithOutput(output),
		WithContext(t.Context()),
		WithRemoteSessions(RemoteSessionConfig{
			Provider:           staticRemoteChatProvider{client: client, runnerID: "runner-1"},
			Profile:            "server-profile",
			ReasoningEffort:    "high",
			EnvironmentProfile: "workspace",
		}),
	)
	server.initialized.Store(true)
	t.Cleanup(server.Shutdown)
	return server
}

func createRemoteACPSession(t *testing.T, server *Server, output *bytes.Buffer, workspace string) acptypes.SessionID {
	t.Helper()
	require.NoError(t, server.handleSessionNew(&acptypes.Request{
		ID:     json.RawMessage(`1`),
		Params: mustJSONRawMessage(t, acptypes.NewSessionRequest{CWD: workspace}),
	}))
	messages := readJSONRPCMessages(t, output)
	require.Len(t, messages, 2)
	response := messages[0]
	result := response["result"].(map[string]any)
	update := messages[1]["params"].(map[string]any)["update"].(map[string]any)
	assert.Equal(t, acptypes.UpdateAvailableCommands, update["sessionUpdate"])
	return acptypes.SessionID(result["sessionId"].(string))
}

func TestRemoteACPParentSurvivesCancelledFirstTurn(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	client := &fakeRemoteChatClient{}
	client.run = func(_ context.Context, request chat.ChatRequest, sink chat.ChatEventSink) (string, error) {
		// Another client can cancel before the daemon's first checkpoint. The
		// resulting done event does not guarantee that the parent was saved.
		cancelled := request.Message == "cancel before checkpoint"
		return request.ConversationID, sink.Send(chat.ChatEvent{Kind: "done", ConversationID: request.ConversationID, Cancelled: cancelled})
	}
	server := newRemoteACPTestServer(t, workspace, client, output)
	meta := map[string]any{"conversationHierarchy": map[string]any{"version": 1, "parentConversationId": "parent"}}
	_, err := server.remoteSessions.newSession(t.Context(), acptypes.NewSessionRequest{CWD: workspace, Meta: meta})
	require.ErrorContains(t, err, "daemon does not support conversation hierarchy")
	assert.Empty(t, client.targets, "reject unsupported hierarchy before opening a workspace")
	client.settings.ConversationHierarchyVersion = 1
	sessionID, err := server.remoteSessions.newSession(t.Context(), acptypes.NewSessionRequest{CWD: workspace, Meta: meta})
	require.NoError(t, err)
	for index, turn := range []struct {
		message    string
		stopReason acptypes.StopReason
	}{
		{"cancel before checkpoint", acptypes.StopReasonCancelled},
		{"retry", acptypes.StopReasonEndTurn},
		{"continue", acptypes.StopReasonEndTurn},
	} {
		prompt := acptypes.PromptRequest{SessionID: sessionID, Prompt: []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: turn.message}}}
		require.NoError(t, server.handleSessionPrompt(&acptypes.Request{ID: mustJSONRawMessage(t, index+1), Params: mustJSONRawMessage(t, prompt)}))
		messages := readJSONRPCMessages(t, output)
		require.Len(t, messages, 1)
		require.Nil(t, messages[0]["error"])
		assert.Equal(t, string(turn.stopReason), messages[0]["result"].(map[string]any)["stopReason"])
	}
	requests := client.recordedRequests()
	require.Len(t, requests, 3)
	for _, request := range requests {
		assert.Equal(t, string(sessionID), request.ConversationID)
		assert.Equal(t, "parent", request.ParentConversationID, "cancellation and successful retries must not discard the requested parent")
	}
	_, err = server.remoteSessions.loadSession(t.Context(), acptypes.LoadSessionRequest{SessionID: sessionID, Meta: meta})
	require.ErrorContains(t, err, "only supported by session/new")
}

func TestRemoteACPDiscoversProfileAfterCapabilityChecks(t *testing.T) {
	client := &fakeRemoteChatClient{settings: chat.ControlPlaneChatSettings{
		ConversationHierarchyVersion: 1, DefaultRunnerID: "runner-1", DefaultRunnerReady: true,
	}}
	client.discover = func(target chat.WorkspaceTarget) (protocol.WorkspaceDiscoverResult, error) {
		assert.Equal(t, 2, client.bootstrapCalls, "model-independent hierarchy and default-runner checks must precede profile discovery")
		assert.Equal(t, chat.WorkspaceTarget{RunnerID: "runner-1", CWD: "/workspace", Profile: "code-search"}, target)
		return protocol.WorkspaceDiscoverResult{CWD: target.CWD}, nil
	}
	manager := newRemoteSessionManager(RemoteSessionConfig{
		Provider: staticRemoteChatProvider{client: client}, Profile: "code-search",
	})
	_, err := manager.newSession(t.Context(), acptypes.NewSessionRequest{
		CWD: "/workspace", Meta: map[string]any{"conversationHierarchy": map[string]any{"version": 1, "parentConversationId": "parent"}},
	})
	require.NoError(t, err)
	assert.Len(t, client.targets, 1)
}

func TestACPConversationHierarchyMetadataValidation(t *testing.T) {
	for _, raw := range []string{
		`null`, `true`, `[]`, `{}`, `{"version":2,"parentConversationId":"parent"}`,
		`{"version":1,"parentConversationId":42}`, `{"version":1,"parentConversationId":" "}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var value any
			require.NoError(t, json.Unmarshal([]byte(raw), &value))
			_, err := acptypes.ConversationHierarchyParent(map[string]any{"conversationHierarchy": value})
			require.Error(t, err)
		})
	}
	parent, err := acptypes.ConversationHierarchyParent(nil)
	require.NoError(t, err)
	assert.Empty(t, parent)
}

func TestRemoteACPNewSessionAndPrompt(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	client := &fakeRemoteChatClient{}
	client.run = func(_ context.Context, request chat.ChatRequest, sink chat.ChatEventSink) (string, error) {
		require.NoError(t, sink.Send(chat.ChatEvent{Kind: "text-delta", Delta: "remote answer"}))
		return request.ConversationID, nil
	}
	server := newRemoteACPTestServer(t, workspace, client, output)
	sessionID := createRemoteACPSession(t, server, output, workspace)

	prompt := acptypes.PromptRequest{
		SessionID: sessionID,
		Prompt: []acptypes.ContentBlock{
			{Type: acptypes.ContentTypeText, Text: "/review target=main"},
			{Type: acptypes.ContentTypeImage, Data: "aGVsbG8=", MimeType: "image/png"},
		},
	}
	require.NoError(t, server.handleSessionPrompt(&acptypes.Request{ID: json.RawMessage(`2`), Params: mustJSONRawMessage(t, prompt)}))

	messages := readJSONRPCMessages(t, output)
	require.Len(t, messages, 2)
	update := messages[0]["params"].(map[string]any)["update"].(map[string]any)
	assert.Equal(t, acptypes.UpdateAgentMessageChunk, update["sessionUpdate"])
	assert.Equal(t, "remote answer", update["content"].(map[string]any)["text"])
	assert.Equal(t, string(acptypes.StopReasonEndTurn), messages[1]["result"].(map[string]any)["stopReason"])

	requests := client.recordedRequests()
	require.Len(t, requests, 1)
	request := requests[0]
	assert.Equal(t, string(sessionID), request.ConversationID)
	assert.Equal(t, "runner-1", request.RunnerID)
	assert.Equal(t, "/review target=main", request.Message)
	assert.NotEmpty(t, request.TurnID)
	assert.Equal(t, "server-profile", request.Profile)
	assert.Equal(t, "high", request.ReasoningEffort)
	assert.Equal(t, "workspace", request.EnvironmentProfile)
	require.Len(t, request.Content, 2)
	assert.Equal(t, "text", request.Content[0].Type)
	assert.Equal(t, "image", request.Content[1].Type)

	require.NoError(t, server.handleSessionPrompt(&acptypes.Request{ID: json.RawMessage(`3`), Params: mustJSONRawMessage(t, prompt)}))
	_ = readJSONRPCMessages(t, output)
	requests = client.recordedRequests()
	require.Len(t, requests, 2)
	assert.NotEqual(t, requests[0].TurnID, requests[1].TurnID)
	assert.Empty(t, requests[1].Profile)
	assert.Empty(t, requests[1].ReasoningEffort)
	assert.Equal(t, "workspace", requests[1].EnvironmentProfile)
	assert.Equal(t, workspace, requests[0].CWD)
	assert.Equal(t, workspace, requests[1].CWD)
}

func TestRemoteACPPromptFinishesBeforeResponse(t *testing.T) {
	workspace := t.TempDir()
	buffer := bytes.NewBuffer(nil)
	server := newRemoteACPTestServer(t, workspace, &fakeRemoteChatClient{}, buffer)
	sessionID := createRemoteACPSession(t, server, buffer, workspace)

	// Deliver the response, but block the write from returning so deferred
	// cleanup cannot race the assertions.
	output := make(extensionACPOutput, 1)
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	server.output = io.MultiWriter(output, writer)
	prompt := acptypes.PromptRequest{
		SessionID: sessionID,
		Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "work"}},
	}
	req := &acptypes.Request{ID: json.RawMessage(`2`), Params: mustJSONRawMessage(t, prompt)}
	done := make(chan error, 1)
	go func() { done <- server.handleSessionPrompt(req) }()
	assert.NotEmpty(t, output.next(t)["result"])

	server.activePromptsMu.Lock()
	assert.NotContains(t, server.activePrompts, sessionID)
	server.activePromptsMu.Unlock()
	server.remoteSessions.mu.Lock()
	assert.False(t, server.remoteSessions.sessions[sessionID].active)
	assert.True(t, server.remoteSessions.sessions[sessionID].started)
	server.remoteSessions.mu.Unlock()

	var written acptypes.Response
	require.NoError(t, json.NewDecoder(reader).Decode(&written))
	require.NoError(t, <-done)
}

func TestOrderedRemoteCancelCannotRacePromptRegistration(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	runCalled := false
	client := &fakeRemoteChatClient{run: func(_ context.Context, request chat.ChatRequest, _ chat.ChatEventSink) (string, error) {
		runCalled = true
		return request.ConversationID, nil
	}}
	server := newRemoteACPTestServer(t, workspace, client, output)
	sessionID := createRemoteACPSession(t, server, output, workspace)

	promptData, err := json.Marshal(acptypes.Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`2`),
		Method:  "session/prompt",
		Params: mustJSONRawMessage(t, acptypes.PromptRequest{
			SessionID: sessionID,
			Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "work"}},
		}),
	})
	require.NoError(t, err)
	promptHandler, handled := server.prepareOrderedRemoteMessage(promptData)
	require.True(t, handled)

	cancelData, err := json.Marshal(acptypes.Notification{
		JSONRPC: "2.0",
		Method:  "session/cancel",
		Params:  mustJSONRawMessage(t, acptypes.CancelRequest{SessionID: sessionID}),
	})
	require.NoError(t, err)
	cancelHandler, handled := server.prepareOrderedRemoteMessage(cancelData)
	require.True(t, handled)
	require.NoError(t, cancelHandler())
	require.NoError(t, promptHandler())
	assert.False(t, runCalled)

	messages := readJSONRPCMessages(t, output)
	require.Len(t, messages, 1)
	assert.Equal(t, string(acptypes.StopReasonCancelled), messages[0]["result"].(map[string]any)["stopReason"])
}

func TestRemoteACPReloadRefreshesCommandsAfterSuccessfulStream(t *testing.T) {
	for _, started := range []bool{false, true} {
		t.Run(map[bool]string{false: "first prompt", true: "existing conversation"}[started], func(t *testing.T) {
			workspace := t.TempDir()
			output := bytes.NewBuffer(nil)
			client := &fakeRemoteChatClient{}
			server := newRemoteACPTestServer(t, workspace, client, output)
			sessionID := createRemoteACPSession(t, server, output, workspace)
			server.remoteSessions.sessions[sessionID].started = started
			discoveries := len(client.targets)
			streamFinished := false
			client.run = func(_ context.Context, request chat.ChatRequest, sink chat.ChatEventSink) (string, error) {
				assert.Equal(t, "/reload", request.Message)
				for range 2 {
					require.NoError(t, sink.Send(chat.ChatEvent{Kind: "resources-reloaded", ConversationID: request.ConversationID, CWD: workspace}))
				}
				assert.Len(t, client.targets, discoveries, "discovery must wait until Run completes")
				require.NoError(t, sink.Send(chat.ChatEvent{Kind: "done", ConversationID: request.ConversationID}))
				streamFinished = true
				return request.ConversationID, nil
			}
			client.discover = func(target chat.WorkspaceTarget) (protocol.WorkspaceDiscoverResult, error) {
				assert.True(t, streamFinished)
				require.True(t, server.remoteSessions.mu.TryLock(), "discovery must not hold the session lock")
				server.remoteSessions.mu.Unlock()
				require.True(t, server.activePromptsMu.TryLock(), "discovery must not hold the prompt lock")
				server.activePromptsMu.Unlock()
				if started {
					assert.Equal(t, string(sessionID), target.ConversationID)
				} else {
					assert.Equal(t, "runner-1", target.RunnerID)
					assert.Equal(t, workspace, target.CWD)
				}
				return protocol.WorkspaceDiscoverResult{Commands: []slashcommands.Command{{Name: "new-command", Description: "New extension command"}}}, nil
			}
			prompt := acptypes.PromptRequest{
				SessionID: sessionID,
				Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "/reload"}},
			}
			require.NoError(t, server.handleSessionPrompt(&acptypes.Request{ID: json.RawMessage("2"), Params: mustJSONRawMessage(t, prompt)}))
			assert.Len(t, client.targets, discoveries+1, "one replacement list per successful reload")
			messages := readJSONRPCMessages(t, output)
			require.Len(t, messages, 2)
			params := messages[0]["params"].(map[string]any)
			assert.Equal(t, string(sessionID), params["sessionId"])
			update := params["update"].(map[string]any)
			assert.Equal(t, acptypes.UpdateAvailableCommands, update["sessionUpdate"])
			var names []string
			for _, command := range update["availableCommands"].([]any) {
				names = append(names, command.(map[string]any)["name"].(string))
			}
			assert.Equal(t, []string{"rename", "reload", "new-command"}, names)
			assert.Equal(t, string(acptypes.StopReasonEndTurn), messages[1]["result"].(map[string]any)["stopReason"])
		})
	}
}

func TestRemoteACPReloadDoesNotRefreshCommandsOnFailure(t *testing.T) {
	for _, outcome := range []string{"reload error", "stream error", "cancelled", "no reload event"} {
		t.Run(outcome, func(t *testing.T) {
			output := bytes.NewBuffer(nil)
			client := &fakeRemoteChatClient{}
			server := newRemoteACPTestServer(t, "", client, output)
			sessionID := createRemoteACPSession(t, server, output, t.TempDir())
			discoveries := len(client.targets)
			client.run = func(_ context.Context, request chat.ChatRequest, sink chat.ChatEventSink) (string, error) {
				if outcome == "stream error" || outcome == "cancelled" {
					require.NoError(t, sink.Send(chat.ChatEvent{Kind: "resources-reloaded", ConversationID: request.ConversationID}))
				}
				require.NoError(t, sink.Send(chat.ChatEvent{Kind: "done", Cancelled: outcome == "cancelled"}))
				if outcome == "reload error" || outcome == "stream error" {
					return request.ConversationID, errors.New(outcome)
				}
				return request.ConversationID, nil
			}
			prompt := acptypes.PromptRequest{
				SessionID: sessionID,
				Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "/reload"}},
			}
			require.NoError(t, server.handleSessionPrompt(&acptypes.Request{ID: json.RawMessage("2"), Params: mustJSONRawMessage(t, prompt)}))
			assert.Len(t, client.targets, discoveries)
			messages := readJSONRPCMessages(t, output)
			require.Len(t, messages, 1, "no command-list notification")
			if outcome == "reload error" || outcome == "stream error" {
				assert.Contains(t, messages[0]["error"].(map[string]any)["message"], outcome)
			} else {
				assert.NotNil(t, messages[0]["result"])
			}
		})
	}
}

func TestRemoteACPLoadReplaysControlPlaneHistory(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	client := &fakeRemoteChatClient{history: chat.ConversationHistory{
		ID:       "conversation-1",
		RunnerID: "runner-1",
		CWD:      workspace,
		Profile:  "server-profile",
		Messages: []conversations.StreamableMessage{
			{Kind: "text", Role: "user", Content: "hello"},
			{Kind: "text", Role: "assistant", Content: "world"},
		},
	}}
	server := newRemoteACPTestServer(t, workspace, client, output)

	require.NoError(t, server.handleSessionLoad(&acptypes.Request{
		ID: json.RawMessage(`1`),
		Params: mustJSONRawMessage(t, acptypes.LoadSessionRequest{
			SessionID: "conversation-1",
			CWD:       workspace,
		}),
	}))

	messages := readJSONRPCMessages(t, output)
	require.Len(t, messages, 4)
	first := messages[0]["params"].(map[string]any)["update"].(map[string]any)
	second := messages[1]["params"].(map[string]any)["update"].(map[string]any)
	assert.Equal(t, acptypes.UpdateUserMessageChunk, first["sessionUpdate"])
	assert.Equal(t, acptypes.UpdateAgentMessageChunk, second["sessionUpdate"])
	assert.NotNil(t, messages[2]["result"])
	commands := messages[3]["params"].(map[string]any)["update"].(map[string]any)
	assert.Equal(t, acptypes.UpdateAvailableCommands, commands["sessionUpdate"])
}

func TestRemoteACPLoadRejectsDifferentRunnerAffinity(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	client := &fakeRemoteChatClient{history: chat.ConversationHistory{ID: "conversation-1", RunnerID: "runner-other"}}
	server := newRemoteACPTestServer(t, workspace, client, output)

	require.NoError(t, server.handleSessionLoad(&acptypes.Request{
		ID: json.RawMessage(`1`),
		Params: mustJSONRawMessage(t, acptypes.LoadSessionRequest{
			SessionID: "conversation-1",
			CWD:       workspace,
		}),
	}))

	response := readJSONRPCMessage(t, output)
	assertRPCErrorCode(t, response, acptypes.ErrCodeInternalError)
	assert.Contains(t, response["error"].(map[string]any)["message"], "runner-other")
}

func TestRemoteACPLoadRequiresExactConversationAffinity(t *testing.T) {
	workspace := t.TempDir()
	tests := []struct {
		name    string
		history chat.ConversationHistory
		wantErr string
	}{
		{
			name:    "returned conversation id differs",
			history: chat.ConversationHistory{ID: "conversation-other", RunnerID: "runner-1", EnvironmentProfile: "workspace"},
			wantErr: "while loading conversation-1",
		},
		{
			name:    "conversation has no runner binding",
			history: chat.ConversationHistory{ID: "conversation-1", EnvironmentProfile: "workspace"},
			wantErr: "not bound to a workspace runner",
		},
		{
			name:    "runner profile differs",
			history: chat.ConversationHistory{ID: "conversation-1", RunnerID: "runner-1", EnvironmentProfile: "other"},
			wantErr: "not requested profile",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := newRemoteSessionManager(RemoteSessionConfig{
				Provider:                   staticRemoteChatProvider{client: &fakeRemoteChatClient{history: tt.history}, runnerID: "runner-1"},
				EnvironmentProfile:         "workspace",
				EnvironmentProfileExplicit: true,
			})

			_, err := manager.loadSession(t.Context(), acptypes.LoadSessionRequest{SessionID: "conversation-1", CWD: workspace})
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestRemoteACPReadinessWaitHasDeadline(t *testing.T) {
	manager := newRemoteSessionManager(RemoteSessionConfig{
		Provider:         blockingRemoteChatProvider{},
		ReadinessTimeout: 10 * time.Millisecond,
	})

	_, err := manager.newSession(t.Context(), acptypes.NewSessionRequest{})
	require.ErrorContains(t, err, "did not become ready within 10ms")
}

func TestRemoteACPCommandsIncludeBuiltInsAndWorkspaceCommands(t *testing.T) {
	client := &fakeRemoteChatClient{discover: func(target chat.WorkspaceTarget) (protocol.WorkspaceDiscoverResult, error) {
		assert.Equal(t, chat.WorkspaceTarget{RunnerID: "runner-1", CWD: "/runner/another-project", EnvironmentProfile: "gpu"}, target)
		return protocol.WorkspaceDiscoverResult{Commands: []slashcommands.Command{
			{Name: "review", Description: "Review the workspace"},
			{Name: "rename", Description: "duplicate"},
		}}, nil
	}}
	manager := newRemoteSessionManager(RemoteSessionConfig{})
	manager.sessions["session-1"] = &remoteSession{id: "session-1", client: client, runnerID: "runner-1", cwd: "/runner/another-project", environmentProfile: "gpu"}

	commands, err := manager.commands(t.Context(), "session-1")
	require.NoError(t, err)
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		names = append(names, command.Name)
	}
	assert.Equal(t, []string{"rename", "reload", "review"}, names)
}

func TestRemoteACPSessionsCanRunConcurrently(t *testing.T) {
	manager := newRemoteSessionManager(RemoteSessionConfig{})
	manager.sessions["session-1"] = &remoteSession{id: "session-1"}
	manager.sessions["session-2"] = &remoteSession{id: "session-2"}

	firstPrompt, err := manager.beginPrompt("session-1")
	require.NoError(t, err)
	assert.True(t, firstPrompt)
	secondPrompt, err := manager.beginPrompt("session-2")
	require.NoError(t, err)
	assert.True(t, secondPrompt)
	_, err = manager.beginPrompt("session-1")
	require.ErrorContains(t, err, "already has an active prompt")

	assert.True(t, manager.isActive("session-1"))
	assert.True(t, manager.isActive("session-2"))
	manager.finishPrompt("session-1", true)
	assert.False(t, manager.isActive("session-1"))
	assert.True(t, manager.isActive("session-2"))
}

func TestRemoteACPRunEOFDetachesWithoutStoppingControlPlane(t *testing.T) {
	workspace := t.TempDir()
	stopCalled := make(chan struct{})
	stopOnce := sync.Once{}
	client := &fakeRemoteChatClient{stop: func(string) { stopOnce.Do(func() { close(stopCalled) }) }}
	server := newRemoteACPTestServer(t, workspace, client, bytes.NewBuffer(nil))
	sessionID := acptypes.SessionID("conversation-1")
	server.remoteSessions.mu.Lock()
	server.remoteSessions.sessions[sessionID] = &remoteSession{id: sessionID, started: true, active: true}
	server.remoteSessions.mu.Unlock()

	server.activePromptsMu.Lock()
	cancelCalled := make(chan struct{})
	cancelOnce := sync.Once{}
	server.activePrompts[sessionID] = &activePrompt{
		remoteClient:  client,
		remoteStarted: true,
		cancel:        func() { cancelOnce.Do(func() { close(cancelCalled) }) },
	}
	server.activePromptsMu.Unlock()

	require.NoError(t, server.Run())
	select {
	case <-cancelCalled:
	default:
		t.Fatal("expected prompt context cancellation")
	}
	select {
	case <-stopCalled:
		t.Fatal("EOF must not stop daemon work")
	default:
	}
}

func TestRemoteACPCancelBeforeRemoteRunSkipsControlPlaneStop(t *testing.T) {
	workspace := t.TempDir()
	cancelled := make(chan struct{})
	client := &fakeRemoteChatClient{stop: func(string) {
		t.Error("control-plane stop must not be called before the remote turn starts")
	}}
	server := newRemoteACPTestServer(t, workspace, client, bytes.NewBuffer(nil))
	sessionID := acptypes.SessionID("conversation-1")
	server.remoteSessions.mu.Lock()
	server.remoteSessions.sessions[sessionID] = &remoteSession{id: sessionID, active: true}
	server.remoteSessions.mu.Unlock()
	server.activePromptsMu.Lock()
	server.activePrompts[sessionID] = &activePrompt{cancel: func() { close(cancelled) }, turnID: "turn-1"}
	server.activePromptsMu.Unlock()

	server.cancelRemotePrompt(sessionID)

	select {
	case <-cancelled:
	default:
		t.Fatal("expected local prompt cancellation")
	}
	server.activePromptsMu.Lock()
	delete(server.activePrompts, sessionID)
	server.activePromptsMu.Unlock()
}

func TestRemoteACPCancelStopsControlPlaneAndCancelsStream(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	started := make(chan struct{})
	stopCalled := make(chan struct{})
	client := &fakeRemoteChatClient{}
	server := newRemoteACPTestServer(t, workspace, client, output)
	sessionID := createRemoteACPSession(t, server, output, workspace)

	client.run = func(ctx context.Context, request chat.ChatRequest, _ chat.ChatEventSink) (string, error) {
		close(started)
		<-ctx.Done()
		return request.ConversationID, ctx.Err()
	}
	stopOnce := sync.Once{}
	client.stop = func(conversationID string) {
		client.mu.Lock()
		client.stopped = append(client.stopped, conversationID)
		client.mu.Unlock()
		stopOnce.Do(func() { close(stopCalled) })
	}

	promptDone := make(chan error, 1)
	go func() {
		promptDone <- server.handleSessionPrompt(&acptypes.Request{
			ID: json.RawMessage(`2`),
			Params: mustJSONRawMessage(t, acptypes.PromptRequest{
				SessionID: sessionID,
				Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "work"}},
			}),
		})
	}()
	<-started

	notification, err := json.Marshal(acptypes.Notification{
		JSONRPC: "2.0",
		Method:  "session/cancel",
		Params:  mustJSONRawMessage(t, acptypes.CancelRequest{SessionID: sessionID}),
	})
	require.NoError(t, err)
	require.NoError(t, server.handleNotification("session/cancel", notification))
	require.NoError(t, <-promptDone)

	messages := readJSONRPCMessages(t, output)
	require.Len(t, messages, 1)
	assert.Equal(t, string(acptypes.StopReasonCancelled), messages[0]["result"].(map[string]any)["stopReason"])
}

func TestRemoteACPCancelUsesPromptClientWithoutWaitingForRunnerReadiness(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	started := make(chan struct{})
	stopped := make(chan string, 1)
	client := &fakeRemoteChatClient{}
	provider := &switchableRemoteChatProvider{client: client, runnerID: "runner-1"}
	server := NewServer(
		WithInput(bytes.NewBuffer(nil)),
		WithOutput(output),
		WithContext(t.Context()),
		WithRemoteSessions(RemoteSessionConfig{Provider: provider}),
	)
	server.initialized.Store(true)
	t.Cleanup(server.Shutdown)
	sessionID := createRemoteACPSession(t, server, output, workspace)
	client.run = func(ctx context.Context, request chat.ChatRequest, _ chat.ChatEventSink) (string, error) {
		close(started)
		<-ctx.Done()
		return request.ConversationID, ctx.Err()
	}
	client.stopTurn = func(conversationID, turnID string) {
		assert.Equal(t, string(sessionID), conversationID)
		stopped <- turnID
	}

	promptDone := make(chan error, 1)
	go func() {
		promptDone <- server.handleSessionPrompt(&acptypes.Request{
			ID: json.RawMessage(`2`),
			Params: mustJSONRawMessage(t, acptypes.PromptRequest{
				SessionID: sessionID,
				Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "work"}},
			}),
		})
	}()
	<-started
	provider.setBlocked(true)

	cancelDone := make(chan error, 1)
	go func() {
		notification, err := json.Marshal(acptypes.Notification{
			JSONRPC: "2.0",
			Method:  "session/cancel",
			Params:  mustJSONRawMessage(t, acptypes.CancelRequest{SessionID: sessionID}),
		})
		if err != nil {
			cancelDone <- err
			return
		}
		cancelDone <- server.handleNotification("session/cancel", notification)
	}()

	select {
	case err := <-cancelDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("remote ACP cancellation waited for runner readiness")
	}
	select {
	case turnID := <-stopped:
		assert.NotEmpty(t, turnID)
	case <-time.After(time.Second):
		t.Fatal("cached control-plane client did not receive the scoped stop")
	}
	require.NoError(t, <-promptDone)
}

func TestRemoteACPCancelFailureStillCancelsLocalPrompt(t *testing.T) {
	workspace := t.TempDir()
	output := bytes.NewBuffer(nil)
	started := make(chan struct{})
	finish := make(chan struct{})
	promptContext := make(chan context.Context, 1)
	client := &fakeRemoteChatClient{stopErr: errors.New("stop unavailable")}
	server := newRemoteACPTestServer(t, workspace, client, output)
	sessionID := createRemoteACPSession(t, server, output, workspace)

	client.run = func(ctx context.Context, request chat.ChatRequest, _ chat.ChatEventSink) (string, error) {
		promptContext <- ctx
		close(started)
		select {
		case <-ctx.Done():
			return request.ConversationID, ctx.Err()
		case <-finish:
			return request.ConversationID, nil
		}
	}

	promptDone := make(chan error, 1)
	go func() {
		promptDone <- server.handleSessionPrompt(&acptypes.Request{
			ID: json.RawMessage(`2`),
			Params: mustJSONRawMessage(t, acptypes.PromptRequest{
				SessionID: sessionID,
				Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "work"}},
			}),
		})
	}()
	<-started

	notification, err := json.Marshal(acptypes.Notification{
		JSONRPC: "2.0",
		Method:  "session/cancel",
		Params:  mustJSONRawMessage(t, acptypes.CancelRequest{SessionID: sessionID}),
	})
	require.NoError(t, err)
	require.NoError(t, server.handleNotification("session/cancel", notification))
	assert.ErrorIs(t, (<-promptContext).Err(), context.Canceled)
	close(finish)
	require.NoError(t, <-promptDone)

	messages := readJSONRPCMessages(t, output)
	require.Len(t, messages, 1)
	assert.Nil(t, messages[0]["result"], "cannot claim daemon cancellation without acknowledgement")
	assert.Contains(t, messages[0]["error"].(map[string]any)["message"], "could not confirm cancellation")
}

func TestRemoteACPCancelTreatsControlPlaneEOFAsCancelled(t *testing.T) {
	workspace := t.TempDir()
	stopRequested := make(chan struct{})
	chatStarted := make(chan struct{})
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/api/chat/slash-commands":
			require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceDiscoverResult{CWD: workspace, EnvironmentProfile: "workspace"}))
		case request.URL.Path == "/api/chat":
			var chatRequest chat.ChatRequest
			require.NoError(t, json.NewDecoder(request.Body).Decode(&chatRequest))
			w.Header().Set("Content-Type", "application/x-ndjson")
			require.NoError(t, json.NewEncoder(w).Encode(chat.ChatEvent{Kind: "conversation", ConversationID: chatRequest.ConversationID}))
			w.(http.Flusher).Flush()
			close(chatStarted)
			<-stopRequested
		case strings.HasPrefix(request.URL.Path, "/api/conversations/") && strings.HasSuffix(request.URL.Path, "/stop"):
			close(stopRequested)
			time.Sleep(50 * time.Millisecond)
			_, _ = w.Write([]byte(`{"stopped":true}`))
		default:
			http.NotFound(w, request)
		}
	}))
	t.Cleanup(controlPlane.Close)
	client, err := chat.NewClient(controlPlane.URL, "", "runner-1")
	require.NoError(t, err)
	output := bytes.NewBuffer(nil)
	server := newRemoteACPTestServer(t, workspace, client, output)
	sessionID := createRemoteACPSession(t, server, output, workspace)

	promptDone := make(chan error, 1)
	go func() {
		promptDone <- server.handleSessionPrompt(&acptypes.Request{
			ID: json.RawMessage(`2`),
			Params: mustJSONRawMessage(t, acptypes.PromptRequest{
				SessionID: sessionID,
				Prompt:    []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "work"}},
			}),
		})
	}()
	<-chatStarted

	notification, err := json.Marshal(acptypes.Notification{
		JSONRPC: "2.0",
		Method:  "session/cancel",
		Params:  mustJSONRawMessage(t, acptypes.CancelRequest{SessionID: sessionID}),
	})
	require.NoError(t, err)
	require.NoError(t, server.handleNotification("session/cancel", notification))
	require.NoError(t, <-promptDone)

	messages := readJSONRPCMessages(t, output)
	require.Len(t, messages, 1)
	assert.Equal(t, string(acptypes.StopReasonCancelled), messages[0]["result"].(map[string]any)["stopReason"])
}

func TestRemoteACPRunnerDirectoriesAndDefaultsArePinnedPerSession(t *testing.T) {
	client := &fakeRemoteChatClient{settings: chat.ControlPlaneChatSettings{DefaultRunnerID: "runner-a", DefaultRunnerReady: true}}
	client.discover = func(target chat.WorkspaceTarget) (protocol.WorkspaceDiscoverResult, error) {
		return protocol.WorkspaceDiscoverResult{CWD: "/runner-only/" + target.CWD, EnvironmentProfile: "resolved", Commands: []slashcommands.Command{{Name: target.CWD}}}, nil
	}
	manager := newRemoteSessionManager(RemoteSessionConfig{Provider: staticRemoteChatProvider{client: client}, EnvironmentProfile: "requested"})
	first, err := manager.newSession(t.Context(), acptypes.NewSessionRequest{CWD: "one"})
	require.NoError(t, err)
	client.settings.DefaultRunnerID = "runner-b"
	second, err := manager.newSession(t.Context(), acptypes.NewSessionRequest{CWD: "two"})
	require.NoError(t, err)
	_, firstRequest := manager.promptTarget(first)
	_, secondRequest := manager.promptTarget(second)
	assert.Equal(t, "runner-a", firstRequest.RunnerID)
	assert.Equal(t, "/runner-only/one", firstRequest.CWD)
	assert.Equal(t, "runner-b", secondRequest.RunnerID)
	assert.Equal(t, "/runner-only/two", secondRequest.CWD)
	assert.Equal(t, "resolved", firstRequest.EnvironmentProfile)
	_, err = manager.commands(t.Context(), first)
	require.NoError(t, err)
	assert.Equal(t, chat.WorkspaceTarget{RunnerID: "runner-a", CWD: "/runner-only/one", EnvironmentProfile: "resolved"}, client.targets[2])
	assert.Empty(t, client.recordedRequests(), "directory validation and command discovery never submit a model turn")
}

func TestRemoteACPLoadUsesStoredAffinityWithoutDefaultRunner(t *testing.T) {
	history := chat.ConversationHistory{ID: "saved", RunnerID: "old-runner", CWD: "/runner-only/saved", EnvironmentProfile: "old-environment", Profile: "old-model-profile"}
	client := &fakeRemoteChatClient{history: history}
	manager := newRemoteSessionManager(RemoteSessionConfig{Provider: staticRemoteChatProvider{client: client}})
	loaded, err := manager.loadSession(t.Context(), acptypes.LoadSessionRequest{SessionID: "saved"})
	require.NoError(t, err)
	assert.Equal(t, history, loaded)
	_, request := manager.promptTarget("saved")
	assert.Equal(t, history.RunnerID, request.RunnerID)
	assert.Equal(t, history.CWD, request.CWD)
	assert.Equal(t, history.EnvironmentProfile, request.EnvironmentProfile)
	assert.Equal(t, []chat.WorkspaceTarget{{ConversationID: "saved"}}, client.targets)
	_, err = manager.commands(t.Context(), "saved")
	require.NoError(t, err)
	assert.Equal(t, chat.WorkspaceTarget{ConversationID: "saved"}, client.targets[1])
	first, err := manager.beginPrompt("saved")
	require.NoError(t, err)
	assert.False(t, first, "resume does not apply new-session defaults")
}

func TestRemoteACPDiscoveryUsesSelectedModelProfileUntilSaved(t *testing.T) {
	for _, profile := range []string{"", "default", "model-profile"} {
		t.Run("profile="+profile, func(t *testing.T) {
			client := &fakeRemoteChatClient{}
			manager := newRemoteSessionManager(RemoteSessionConfig{Provider: staticRemoteChatProvider{client: client, runnerID: "runner"}, Profile: profile, EnvironmentProfile: "environment"})
			id, err := manager.newSession(t.Context(), acptypes.NewSessionRequest{CWD: "/runner/project"})
			require.NoError(t, err)
			_, err = manager.commands(t.Context(), id)
			require.NoError(t, err)
			target := chat.WorkspaceTarget{RunnerID: "runner", CWD: "/runner/project", Profile: profile, EnvironmentProfile: "environment"}
			assert.Equal(t, []chat.WorkspaceTarget{target, target}, client.targets)
			manager.finishPrompt(id, true)
			_, err = manager.commands(t.Context(), id)
			require.NoError(t, err)
			assert.Equal(t, chat.WorkspaceTarget{ConversationID: string(id)}, client.targets[2])
			assert.Empty(t, client.recordedRequests(), "discovery must not submit a model turn")
		})
	}
}

func TestRemoteACPResumeRejectsReplacementBeforeDiscovery(t *testing.T) {
	for _, name := range []string{"cwd", "runner", "model-profile", "environment-profile"} {
		t.Run(name, func(t *testing.T) {
			client := &fakeRemoteChatClient{history: chat.ConversationHistory{ID: "saved", RunnerID: "stored-runner", CWD: "/runner-only/saved", Profile: "stored-model", EnvironmentProfile: "stored-environment"}}
			config := RemoteSessionConfig{Provider: staticRemoteChatProvider{client: client}}
			request := acptypes.LoadSessionRequest{SessionID: "saved", CWD: client.history.CWD}
			switch name {
			case "cwd":
				request.CWD = t.TempDir()
			case "runner":
				config.Provider = staticRemoteChatProvider{client: client, runnerID: "replacement"}
			case "model-profile":
				config.Profile = "replacement"
			case "environment-profile":
				config.EnvironmentProfile, config.EnvironmentProfileExplicit = "", true
			}
			manager := newRemoteSessionManager(config)
			_, err := manager.loadSession(t.Context(), request)
			require.Error(t, err)
			assert.Empty(t, client.targets)
			assert.Empty(t, client.recordedRequests())
			assert.False(t, manager.hasSession("saved"))
		})
	}
}

func TestRemoteACPDiscoveryFailureDoesNotCreateSession(t *testing.T) {
	for _, message := range []string{"runner does not support workspace discovery", "directory does not exist", "runner is offline", "unknown environment profile"} {
		t.Run(message, func(t *testing.T) {
			client := &fakeRemoteChatClient{discover: func(chat.WorkspaceTarget) (protocol.WorkspaceDiscoverResult, error) {
				return protocol.WorkspaceDiscoverResult{}, errors.New(message)
			}}
			manager := newRemoteSessionManager(RemoteSessionConfig{Provider: staticRemoteChatProvider{client: client, runnerID: "runner"}})
			_, err := manager.newSession(t.Context(), acptypes.NewSessionRequest{CWD: t.TempDir()})
			require.ErrorContains(t, err, message)
			assert.Empty(t, manager.sessions)
			assert.Empty(t, client.recordedRequests())
		})
	}
}

func TestRemoteACPOptionsAreValidatedAndClonedBeforeEffects(t *testing.T) {
	client := &fakeRemoteChatClient{}
	provider := staticRemoteChatProvider{client: client, runnerID: "runner"}
	invalid := newRemoteSessionManager(RemoteSessionConfig{Provider: provider, Options: &llmtypes.ExecutionOptions{MaxTurns: new(-1)}})
	_, err := invalid.newSession(t.Context(), acptypes.NewSessionRequest{CWD: "/runner-only"})
	require.ErrorContains(t, err, "maxTurns")
	assert.Empty(t, client.targets)

	options := &llmtypes.ExecutionOptions{Model: new("alias"), NoTools: new(false), MaxTurns: new(0), AllowedTools: new([]string{"file_read"})}
	manager := newRemoteSessionManager(RemoteSessionConfig{Provider: provider, Options: options})
	*options.Model = "mutated"
	(*options.AllowedTools)[0] = "mutated"
	sessionID, err := manager.newSession(t.Context(), acptypes.NewSessionRequest{CWD: "/runner-only"})
	require.NoError(t, err)
	_, first := manager.promptTarget(sessionID)
	assert.Equal(t, "alias", *first.Options.Model)
	assert.Equal(t, new([]string{"file_read"}), first.Options.AllowedTools)
	*first.Options.NoTools = true
	manager.finishPrompt(sessionID, true)
	_, second := manager.promptTarget(sessionID)
	assert.Nil(t, second.Options.Model, "subsequent prompts use daemon-frozen model semantics")
	assert.Equal(t, new(false), second.Options.NoTools)
	assert.Equal(t, new(0), second.Options.MaxTurns)
	assert.Equal(t, new([]string{"file_read"}), second.Options.AllowedTools)
}

func TestRemoteACPUncertainSubmissionIsNotRepeated(t *testing.T) {
	output := new(bytes.Buffer)
	client := &fakeRemoteChatClient{run: func(_ context.Context, request chat.ChatRequest, _ chat.ChatEventSink) (string, error) {
		return request.ConversationID, errors.New("stream disconnected")
	}}
	server := newRemoteACPTestServer(t, "", client, output)
	id := createRemoteACPSession(t, server, output, "/runner-only")
	request := &acptypes.Request{ID: json.RawMessage(`2`), Params: mustJSONRawMessage(t, acptypes.PromptRequest{SessionID: id, Prompt: []acptypes.ContentBlock{{Type: acptypes.ContentTypeText, Text: "side effect"}}})}
	require.NoError(t, server.handleSessionPrompt(request))
	response := readJSONRPCMessage(t, output)
	assert.Contains(t, response["error"].(map[string]any)["message"], "before sending it again")
	assert.Contains(t, response["error"].(map[string]any)["message"], string(id))
	require.NoError(t, server.handleSessionPrompt(request))
	response = readJSONRPCMessage(t, output)
	assert.Contains(t, response["error"].(map[string]any)["message"], "previous message may still be running")
	assert.Len(t, client.recordedRequests(), 1)
}
