package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/localstate"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// projectDaemon records project requests and chat submissions.
type projectDaemon struct {
	*httptest.Server
	projects []projects.Project
	requests []string
	turns    []chat.ChatRequest
}

func newProjectDaemon(t *testing.T, hostID string, saved ...projects.Project) *projectDaemon {
	t.Helper()
	daemon := &projectDaemon{projects: saved}
	respond := func(w http.ResponseWriter, value any) {
		assert.NoError(t, json.NewEncoder(w).Encode(value))
	}
	daemon.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/projects") {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			daemon.requests = append(daemon.requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		}
		switch {
		case r.URL.Path == "/api/projects" && r.Method == http.MethodGet:
			respond(w, map[string]any{"projects": daemon.projects})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/projects/"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(r.URL.Path, "/api/projects"):
			respond(w, projects.Project{ID: "saved", Settings: projects.Settings{Name: "Saved", CWD: "/src/saved"}})
		case r.URL.Path == "/api/runners":
			respond(w, runnerListAPIResponse{Runners: []runnerregistry.Runner{
				{ID: "runner-mac", DisplayName: "mac", Connected: true, Status: runnerregistry.RunnerStatusIdle},
				{ID: "runner-linux", DisplayName: "linux", Connected: true, Status: runnerregistry.RunnerStatusIdle},
			}})
		case r.URL.Path == "/api/chat/settings":
			respond(w, chat.ControlPlaneChatSettings{
				CurrentProfile:      cmp.Or(r.URL.Query().Get("profile"), "daemon"),
				DefaultRunnerID:     "runner-default",
				DefaultRunnerHostID: hostID,
				DefaultRunnerReady:  true,
			})
		case r.URL.Path == "/api/chat/cwd-suggestions":
			respond(w, protocol.WorkspaceCWDHintsResult{BaseDir: cmp.Or(r.URL.Query().Get("cwd"), "/runner/startup")})
		case r.URL.Path == "/api/chat/slash-commands":
			respond(w, protocol.WorkspaceDiscoverResult{
				CWD:                r.URL.Query().Get("cwd"),
				EnvironmentProfile: chat.NormalizeEnvironmentProfile(r.URL.Query().Get("environmentProfile")),
			})
		case r.URL.Path == "/api/chat":
			var request chat.ChatRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			daemon.turns = append(daemon.turns, request)
			respond(w, chat.ChatEvent{Kind: "done", ConversationID: request.ConversationID})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(daemon.Close)
	return daemon
}

func (d *projectDaemon) run(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	cmd := newProjectCommand()
	cmd.PersistentFlags().String("profile", "", "")
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	var output bytes.Buffer
	cmd.SetIn(strings.NewReader(input))
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	cmd.SetArgs(append(args, "--server="+d.URL, "--auth-token=client"))
	err := cmd.ExecuteContext(t.Context())
	return output.String(), err
}

// thisHost returns the identity and directory a same-machine runner would share.
func thisHost(t *testing.T) (hostID, cwd string) {
	t.Helper()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	store, err := localstate.NewStore()
	require.NoError(t, err)
	identity, err := store.LoadOrCreateHostIdentity()
	require.NoError(t, err)
	cwd, err = os.Getwd()
	require.NoError(t, err)
	return identity.InstanceID, cwd
}

func TestProjectCommands(t *testing.T) {
	hostID, cwd := thisHost(t)
	encodedCWD, err := json.Marshal(cwd)
	require.NoError(t, err)
	webshop := projects.Project{
		ID:                "20261226T1-aa",
		Settings:          projects.Settings{Name: "Webshop", RunnerID: "runner-mac", CWD: "/src/webshop"},
		ConversationCount: 3,
	}

	for name, test := range map[string]struct {
		hostID, input, want, wantErr string
		args                         []string
		requests                     []string
	}{
		"list":             {args: []string{"list"}, want: "/src/webshop"},
		"list as JSON":     {args: []string{"list", "--json"}, want: `"conversationCount": 3`},
		"show by name":     {args: []string{"show", "webshop"}, want: "Model profile:   server default"},
		"show by prefix":   {args: []string{"show", "20261226T1"}, want: "Webshop"},
		"show missing":     {args: []string{"show", "api"}, wantErr: "was not found"},
		"create elsewhere": {args: []string{"create", "API"}, requests: []string{`POST /api/projects {"name":"API"}`}},
		"create here": {
			hostID:   hostID,
			args:     []string{"create", "API", "--include-conversations"},
			requests: []string{`POST /api/projects {"name":"API","cwd":` + string(encodedCWD) + `,"includeFolderConversations":true}`},
		},
		"create without a folder": {
			hostID:   hostID,
			args:     []string{"create", "API", "--cwd="},
			requests: []string{`POST /api/projects {"name":"API"}`},
		},
		"create on a runner": {
			hostID:   hostID,
			args:     []string{"create", "API", "--runner=linux", "--profile=work", "--runner-profile=gpu"},
			requests: []string{`POST /api/projects {"name":"API","runnerId":"runner-linux","profile":"work","environmentProfile":"gpu"}`},
		},
		"update only what is given": {
			args:     []string{"update", "webshop", "--name=Shop", "--profile="},
			requests: []string{`PATCH /api/projects/20261226T1-aa {"name":"Shop","profile":""}`},
		},
		"update nothing":  {args: []string{"update", "webshop"}, wantErr: "choose what to change"},
		"delete":          {args: []string{"delete", "webshop"}, input: "y\n", want: "Its conversations were kept.", requests: []string{"DELETE /api/projects/20261226T1-aa"}},
		"delete declined": {args: []string{"delete", "webshop"}, input: "\n", want: "Its 3 conversation(s) will be kept. [y/N]: Deletion cancelled."},
		"delete unasked":  {args: []string{"delete", "webshop", "--no-confirm"}, requests: []string{"DELETE /api/projects/20261226T1-aa"}},
	} {
		t.Run(name, func(t *testing.T) {
			daemon := newProjectDaemon(t, test.hostID, webshop)
			output, err := daemon.run(t, test.input, test.args...)
			if test.wantErr != "" {
				assert.ErrorContains(t, err, test.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Contains(t, output, test.want)
			assert.Equal(t, test.requests, daemon.requests)
		})
	}

	output, err := newProjectDaemon(t, "").run(t, "", "list")
	require.NoError(t, err)
	assert.Contains(t, output, "No projects")
}

func TestSelectProjectRequiresOneMatch(t *testing.T) {
	list := []projects.Project{
		{ID: "aa-1", Settings: projects.Settings{Name: "Webshop"}},
		{ID: "aa-2", Settings: projects.Settings{Name: "webshop"}},
		{ID: "webshop", Settings: projects.Settings{Name: "Other"}},
	}
	project, err := selectProject(list, "webshop")
	require.NoError(t, err)
	assert.Equal(t, "Other", project.Name, "an exact ID wins over names")
	project, err = selectProject(list[:2], "aa-2")
	require.NoError(t, err)
	assert.Equal(t, "aa-2", project.ID)
	_, err = selectProject(list[:2], "Webshop")
	assert.ErrorContains(t, err, "aa-1 (Webshop), aa-2 (webshop)")
	_, err = selectProject(list, " ")
	assert.ErrorContains(t, err, "name or ID is required")
}

func TestNewConversationsUseTheChosenProject(t *testing.T) {
	hostID, cwd := thisHost(t)
	webshop := projects.Project{
		ID: "webshop",
		Settings: projects.Settings{
			Name:               "Webshop",
			RunnerID:           "runner-mac",
			CWD:                "/src/webshop",
			Profile:            "work",
			EnvironmentProfile: "gpu",
		},
	}
	plain := projects.Project{ID: "plain", Settings: projects.Settings{Name: "Plain"}}

	for name, test := range map[string]struct {
		args []string
		// run sends what the user chose and leaves the rest to the server. chat
		// shows the settings first, so it sends all of them.
		run, chat chat.ChatRequest
	}{
		"defaults": {
			args: []string{"--project=Webshop"},
			run:  chat.ChatRequest{ProjectID: "webshop"},
			chat: chat.ChatRequest{ProjectID: "webshop", RunnerID: "runner-mac", CWD: "/src/webshop", Profile: "work", EnvironmentProfile: "gpu"},
		},
		"explicit settings": {
			args: []string{"--project=Webshop", "--cwd=/src/worktree", "--profile=personal", "--runner-profile=default"},
			run:  chat.ChatRequest{ProjectID: "webshop", CWD: "/src/worktree", Profile: "personal", EnvironmentProfile: "default"},
			chat: chat.ChatRequest{ProjectID: "webshop", RunnerID: "runner-mac", CWD: "/src/worktree", Profile: "personal", EnvironmentProfile: "default"},
		},
		"another runner": {
			args: []string{"--project=Webshop", "--runner=linux"},
			run:  chat.ChatRequest{ProjectID: "webshop", RunnerID: "runner-linux"},
			chat: chat.ChatRequest{ProjectID: "webshop", RunnerID: "runner-linux", CWD: "/runner/startup", Profile: "work", EnvironmentProfile: "default"},
		},
		"project without a folder": {
			args: []string{"--project=Plain"},
			run:  chat.ChatRequest{ProjectID: "plain", RunnerID: "runner-default", CWD: cwd},
			chat: chat.ChatRequest{ProjectID: "plain", RunnerID: "runner-default", CWD: cwd, Profile: "daemon", EnvironmentProfile: "default"},
		},
	} {
		sent := func(t *testing.T, daemon *projectDaemon) chat.ChatRequest {
			require.Len(t, daemon.turns, 1)
			turn := daemon.turns[0]
			return chat.ChatRequest{
				ProjectID:          turn.ProjectID,
				RunnerID:           turn.RunnerID,
				CWD:                turn.CWD,
				Profile:            turn.Profile,
				EnvironmentProfile: turn.EnvironmentProfile,
			}
		}
		sink := &remoteRunSink{output: io.Discard, diagnostics: io.Discard}
		t.Run("run/"+name, func(t *testing.T) {
			daemon := newProjectDaemon(t, hostID, webshop, plain)
			cmd := remoteRunCommandForTest()
			require.NoError(t, cmd.ParseFlags(test.args))
			request := withDevNullStdin(t, func() chat.ChatRequest {
				request, _, err := remoteRunRequest(cmd, []string{"hello"})
				require.NoError(t, err)
				return request
			})
			client, err := prepareOneShotRunner(t.Context(), cmd, daemon.URL, "client", &request)
			require.NoError(t, err)
			_, err = client.Run(t.Context(), request, sink)
			require.NoError(t, err)
			assert.Equal(t, test.run, sent(t, daemon))
		})
		t.Run("chat/"+name, func(t *testing.T) {
			daemon := newProjectDaemon(t, hostID, webshop, plain)
			args := append(slices.Clone(test.args), "--server="+daemon.URL)
			config, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, args...))
			require.NoError(t, err)
			_, err = config.Runner.Run(t.Context(), chat.ChatRequest{
				ConversationID: "new",
				Message:        "hello",
				CWD:            config.CWD,
				Profile:        config.Profile,
			}, sink)
			require.NoError(t, err)
			assert.Equal(t, test.chat, sent(t, daemon))
		})
	}
}

func TestProjectAppliesOnlyToNewConversations(t *testing.T) {
	for _, flags := range [][]string{{"--resume=saved"}, {"--follow", "--cwd=/src"}} {
		args := append([]string{"--project=webshop"}, flags...)
		cmd := remoteRunCommandForTest()
		require.NoError(t, cmd.ParseFlags(args))
		_, _, err := remoteRunRequest(cmd, []string{"hello"})
		require.ErrorIs(t, err, errProjectNewConversations)
		_, err = prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, args...))
		require.ErrorIs(t, err, errProjectNewConversations)
	}
}
