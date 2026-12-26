package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/pkg/errors"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// projectFixture is a real server whose runs are recorded instead of executed.
type projectFixture struct {
	*conversationMoveFixture
	runs chan chat.ChatRequest
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	fixture := &projectFixture{
		conversationMoveFixture: newConversationMoveFixture(t),
		runs:                    make(chan chat.ChatRequest, 16),
	}
	fixture.server.chatRunner = &mockChatRunner{runFunc: func(_ context.Context, req ChatRequest, _ ChatEventSink) (string, error) {
		fixture.runs <- req
		return req.ConversationID, nil
	}}
	return fixture
}

// registerFolders registers a runner that resolves the given folder names.
func (f *projectFixture) registerFolders(t *testing.T, name string, folders map[string]string) protocol.RegisterResult {
	t.Helper()
	registered, link := f.register(t, name, "ready")
	link.call = func(_ context.Context, method string, params, result any) error {
		assert.Equal(t, protocol.MethodWorkspaceCWDHints, method)
		folder, found := folders[params.(protocol.WorkspaceCWDHintsParams).CWD]
		if !found {
			return errors.New("no such directory")
		}
		result.(*protocol.WorkspaceCWDHintsResult).BaseDir = folder
		return nil
	}
	return registered
}

func (f *projectFixture) create(t *testing.T, settings projects.Settings) projects.Project {
	t.Helper()
	project, err := f.client.CreateProject(t.Context(), projects.CreateRequest{Settings: settings})
	require.NoError(t, err)
	return project
}

func (f *projectFixture) request(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, f.url+path, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer web-secret")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, string(data)
}

// chat runs one turn and returns what the server asked the runner to do.
func (f *projectFixture) chat(t *testing.T, request chat.ChatRequest) chat.ChatRequest {
	t.Helper()
	request.Message = "hello"
	_, err := f.client.Run(t.Context(), request, &recordingChatSink{})
	require.NoError(t, err)
	select {
	case run := <-f.runs:
		return run
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the turn did not run")
		return chat.ChatRequest{}
	}
}

func (f *projectFixture) project(t *testing.T, conversationID string) string {
	t.Helper()
	projectID, _, err := f.server.projects.Membership(t.Context(), conversationID)
	require.NoError(t, err)
	return projectID
}

func TestProjectAPI(t *testing.T) {
	f := newProjectFixture(t)
	mac := f.registerFolders(t, "mac", map[string]string{"~/webshop": "/Users/me/webshop"})
	offline, _ := f.register(t, "linux", "offline")

	list, err := f.client.ListProjects(t.Context())
	require.NoError(t, err)
	assert.Empty(t, list)
	project := f.create(t, projects.Settings{
		Name:               " Webshop ",
		RunnerID:           mac.RunnerID,
		CWD:                "~/webshop",
		Profile:            "work",
		EnvironmentProfile: "default",
	})
	assert.Equal(t, projects.Settings{
		Name:     "Webshop",
		RunnerID: mac.RunnerID,
		CWD:      "/Users/me/webshop",
		Profile:  "work",
	}, project.Settings, "the folder is saved as the runner reports it")
	status, body := f.request(t, http.MethodGet, "/api/projects/"+project.ID, "")
	assert.Equal(t, http.StatusOK, status)
	var loaded projects.Project
	require.NoError(t, json.Unmarshal([]byte(body), &loaded))
	assert.Equal(t, project, loaded)

	for name, test := range map[string]struct {
		method, path, body string
		status             int
		want               string
	}{
		"unknown field":       {http.MethodPost, "/api/projects", `{"name":"A","color":"red"}`, http.StatusBadRequest, "invalid project request"},
		"no name":             {http.MethodPost, "/api/projects", `{}`, http.StatusBadRequest, "needs a name"},
		"no runner":           {http.MethodPost, "/api/projects", `{"name":"A","cwd":"/src"}`, http.StatusBadRequest, "choose a runner"},
		"unknown runner":      {http.MethodPost, "/api/projects", `{"name":"A","runnerId":"missing"}`, http.StatusBadRequest, "was not found"},
		"unusable folder":     {http.MethodPost, "/api/projects", `{"name":"A","runnerId":"` + mac.RunnerID + `","cwd":"~/missing"}`, http.StatusBadRequest, "could not use this folder: no such directory"},
		"offline folder":      {http.MethodPost, "/api/projects", `{"name":"A","runnerId":"` + offline.RunnerID + `","cwd":"~/src"}`, http.StatusBadRequest, "absolute path"},
		"missing project":     {http.MethodGet, "/api/projects/missing", "", http.StatusNotFound, "project not found"},
		"update missing":      {http.MethodPatch, "/api/projects/missing", `{"name":"A"}`, http.StatusNotFound, "project not found"},
		"delete missing":      {http.MethodDelete, "/api/projects/missing", "", http.StatusNotFound, "project not found"},
		"assign missing chat": {http.MethodPut, "/api/conversations/missing/project", `{"projectId":"` + project.ID + `"}`, http.StatusNotFound, "conversation not found"},
		"assign to nothing":   {http.MethodPut, "/api/conversations/missing/project", `{}`, http.StatusBadRequest, "projectId is required"},
		"remove missing chat": {http.MethodDelete, "/api/conversations/missing/project", "", http.StatusNotFound, "conversation not found"},
	} {
		t.Run(name, func(t *testing.T) {
			status, body := f.request(t, test.method, test.path, test.body)
			assert.Equal(t, test.status, status)
			assert.Contains(t, body, test.want)
		})
	}

	// Renaming does not need the folder to still exist.
	f.server.runnerRegistry.Detach(mac.RunnerID, mac.ConnectionID, mac.Generation, nil)
	project, err = f.client.UpdateProject(t.Context(), project.ID, projects.UpdateRequest{Name: new("Shop")})
	require.NoError(t, err)
	assert.Equal(t, "Shop", project.Name)
	assert.Equal(t, "/Users/me/webshop", project.CWD)

	// An offline runner cannot resolve a folder, so it must be absolute.
	project, err = f.client.UpdateProject(t.Context(), project.ID, projects.UpdateRequest{
		RunnerID: new(offline.RunnerID),
		CWD:      new("/home/me/webshop/"),
	})
	require.NoError(t, err)
	assert.Equal(t, "/home/me/webshop", project.CWD)

	require.NoError(t, f.client.DeleteProject(t.Context(), project.ID))
	list, err = f.client.ListProjects(t.Context())
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestConversationProjectAssignmentAndFilters(t *testing.T) {
	f := newProjectFixture(t)
	project := f.create(t, projects.Settings{Name: "Webshop"})
	for _, id := range []string{"first", "second"} {
		record := convtypes.NewConversationRecord(id)
		record.Provider, record.RawMessages = "openai", json.RawMessage("[]")
		f.save(t, record)
	}

	status, body := f.request(t, http.MethodPut, "/api/conversations/first/project", `{"projectId":"`+project.ID+`"}`)
	require.Equal(t, http.StatusOK, status, body)
	for _, format := range []string{"", "?format=stream"} {
		_, body = f.request(t, http.MethodGet, "/api/conversations/first"+format, "")
		assert.Contains(t, body, `"projectId":"`+project.ID+`"`)
	}
	forked, err := f.client.ForkConversation(t.Context(), "first")
	require.NoError(t, err)
	assert.Equal(t, project.ID, f.project(t, forked), "a fork joins the source's project")
	count := func(projectID string) int {
		result, err := f.client.QueryConversations(t.Context(), conversations.ListConversationsRequest{ProjectID: projectID})
		require.NoError(t, err)
		return result.Total
	}
	assert.Equal(t, 2, count(project.ID))
	assert.Equal(t, 1, count(projects.Unassigned))

	status, _ = f.request(t, http.MethodDelete, "/api/conversations/first/project", "")
	require.Equal(t, http.StatusNoContent, status)
	assert.Empty(t, f.project(t, "first"))
	require.NoError(t, f.client.DeleteProject(t.Context(), project.ID))
	assert.Equal(t, 3, count(projects.Unassigned), "deleting a project keeps its conversations")
}

func TestNewConversationUsesProjectDefaults(t *testing.T) {
	f := newProjectFixture(t)
	mac := f.registerFolders(t, "mac", map[string]string{"/src/webshop": "/src/webshop"})
	linux := f.registerFolders(t, "linux", nil)
	project := f.create(t, projects.Settings{
		Name:               "Webshop",
		RunnerID:           mac.RunnerID,
		CWD:                "/src/webshop",
		Profile:            "work",
		EnvironmentProfile: "gpu",
	})

	for name, test := range map[string]struct {
		request, want chat.ChatRequest
	}{
		"defaults": {
			want: chat.ChatRequest{RunnerID: mac.RunnerID, CWD: "/src/webshop", Profile: "work", EnvironmentProfile: "gpu"},
		},
		"explicit settings": {
			request: chat.ChatRequest{RunnerID: mac.RunnerID, CWD: "/src/worktree", Profile: "personal", EnvironmentProfile: "default"},
			want:    chat.ChatRequest{RunnerID: mac.RunnerID, CWD: "/src/worktree", Profile: "personal", EnvironmentProfile: "default"},
		},
		"another runner": {
			request: chat.ChatRequest{RunnerID: linux.RunnerID},
			want:    chat.ChatRequest{RunnerID: linux.RunnerID, Profile: "work"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			test.request.ProjectID = project.ID
			run := f.chat(t, test.request)
			assert.Equal(t, test.want, chat.ChatRequest{
				RunnerID:           run.RunnerID,
				CWD:                run.CWD,
				Profile:            run.Profile,
				EnvironmentProfile: run.EnvironmentProfile,
			})
			assert.Equal(t, project.ID, f.project(t, run.ConversationID))
		})
	}

	plain := f.chat(t, chat.ChatRequest{})
	assert.Empty(t, plain.RunnerID+plain.CWD+plain.Profile+plain.EnvironmentProfile)
	assert.Empty(t, f.project(t, plain.ConversationID))

	_, err := f.client.Run(t.Context(), chat.ChatRequest{ProjectID: "missing", Message: "hello"}, &recordingChatSink{})
	var response *chat.ControlPlaneHTTPError
	require.ErrorAs(t, err, &response)
	assert.Equal(t, http.StatusNotFound, response.StatusCode)
}

func TestProjectMembershipFollowsTheConversation(t *testing.T) {
	f := newProjectFixture(t)
	mac := f.registerFolders(t, "mac", map[string]string{"/src": "/src"})
	webshop := f.create(t, projects.Settings{
		Name:     "Webshop",
		RunnerID: mac.RunnerID,
		CWD:      "/src",
	})
	other := f.create(t, projects.Settings{Name: "Other"})

	// A first turn that failed before saving keeps its project when sent again.
	first := f.chat(t, chat.ChatRequest{ConversationID: "parent", ProjectID: webshop.ID})
	assert.Equal(t, "/src", first.CWD)
	again := f.chat(t, chat.ChatRequest{ConversationID: "parent"})
	assert.Equal(t, "/src", again.CWD)
	assert.Equal(t, webshop.ID, f.project(t, "parent"))

	// A saved conversation keeps its own project and settings.
	f.save(t, convtypes.NewConversationRecord("parent"))
	next := f.chat(t, chat.ChatRequest{ConversationID: "parent", ProjectID: webshop.ID})
	assert.Empty(t, next.CWD)
	_, err := f.client.Run(t.Context(), chat.ChatRequest{ConversationID: "parent", ProjectID: other.ID, Message: "hello"}, &recordingChatSink{})
	assert.ErrorContains(t, err, "applies only to a new conversation")

	child := f.chat(t, chat.ChatRequest{ConversationID: "child", ParentConversationID: "parent"})
	assert.Equal(t, webshop.ID, f.project(t, "child"), "a child joins its parent's project")
	assert.Empty(t, child.CWD, "the child's creator chooses where it works")
	_, err = f.client.Run(t.Context(), chat.ChatRequest{
		ConversationID:       "stray",
		ParentConversationID: "parent",
		ProjectID:            other.ID,
		Message:              "hello",
	}, &recordingChatSink{})
	assert.ErrorContains(t, err, "uses its parent's project")
	assert.Empty(t, f.project(t, "stray"))
}

func TestProjectTurnRetryAndDeletionDuringRun(t *testing.T) {
	f := newProjectFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	f.server.chatRunner = &mockChatRunner{runFunc: func(_ context.Context, req ChatRequest, _ ChatEventSink) (string, error) {
		assert.Equal(t, "work", req.Profile)
		close(started)
		<-release
		return req.ConversationID, nil
	}}
	project := f.create(t, projects.Settings{Name: "Webshop", Profile: "work"})
	request := chat.ChatRequest{ConversationID: "chat", TurnID: "turn", ProjectID: project.ID, Message: "hello"}
	finished := make(chan error, 1)
	go func() {
		_, err := f.client.Run(t.Context(), request, &recordingChatSink{})
		finished <- err
	}()
	<-started

	err := f.client.DeleteProject(t.Context(), project.ID)
	var response *chat.ControlPlaneHTTPError
	require.ErrorAs(t, err, &response)
	assert.Equal(t, http.StatusConflict, response.StatusCode)
	// The same request still names the same turn after the defaults change.
	_, err = f.client.UpdateProject(t.Context(), project.ID, projects.UpdateRequest{Profile: new("personal")})
	require.NoError(t, err)
	_, err = f.client.Run(t.Context(), request, &recordingChatSink{})
	var pending *chat.TurnPendingError
	require.ErrorAs(t, err, &pending)

	close(release)
	require.NoError(t, <-finished)
	require.NoError(t, f.client.DeleteProject(t.Context(), project.ID))
}

func TestVoiceConversationUsesProjectDefaults(t *testing.T) {
	f := newProjectFixture(t)
	t.Setenv("OPENAI_API_KEY", "voice-test")
	viper.Set("profiles.coding", map[string]any{"provider": "openai", "model": "profile-model"})
	t.Cleanup(viper.Reset)
	session := &testRealtimeSession{events: make(chan llmtypes.RealtimeEvent, 16)}
	f.server.realtime = &testRealtimeProvider{session: session}
	t.Cleanup(f.server.closeRealtimeCalls)
	mac := f.registerFolders(t, "mac", map[string]string{"/src/webshop": "/src/webshop"})
	project := f.create(t, projects.Settings{
		Name:               "Webshop",
		RunnerID:           mac.RunnerID,
		CWD:                "/src/webshop",
		Profile:            "coding",
		EnvironmentProfile: "gpu",
	})
	other := f.create(t, projects.Settings{Name: "Other"})
	start := func(projectID string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{
			"offer": "sdp",
			"chat":  chat.ChatRequest{ConversationID: "voice", ProjectID: projectID},
		})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		f.server.handleRealtime(response, realtimeRequest(t, http.MethodPost, "/api/realtime", string(body), "browser"))
		return response
	}

	response := start(project.ID)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	record := f.load(t, "voice")
	assert.Equal(t, "/src/webshop", record.CWD)
	assert.Equal(t, "coding", resolveConversationProfile(record.Metadata))
	affinity, found, err := f.server.runnerRegistry.ResolveConversationAffinity(t.Context(), "voice")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, mac.RunnerID, affinity.RunnerID)
	assert.Equal(t, "gpu", affinity.EnvironmentProfile)
	assert.Equal(t, project.ID, f.project(t, "voice"))
	f.server.realtimeMu.Lock()
	for _, call := range f.server.realtimeCalls {
		assert.Empty(t, call.chat.ProjectID, "work the call starts later must not name a project")
	}
	f.server.realtimeMu.Unlock()

	response = start(other.ID)
	assert.Equal(t, http.StatusConflict, response.Code)
	assert.Contains(t, response.Body.String(), "conversation's project")
}
