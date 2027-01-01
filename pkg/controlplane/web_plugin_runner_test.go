package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type runnerRPCFixture struct {
	server       *Server
	link         *runnerAPITestLink
	runnerID     string
	path         string
	draft, saved string
	token, csrf  string
}

func newRunnerRPCFixture(t *testing.T, capable bool) runnerRPCFixture {
	t.Helper()
	s := newWebPluginTestServer(t, &ServerConfig{WebAuthMode: WebAuthModeOIDC, AuthToken: "admin"})
	s.runnerRegistry = newRunnerTestServer(t, "").runnerRegistry
	s.conversationService = &mockConversationService{getFunc: func(_ context.Context, id string) (*conversations.GetConversationResponse, error) {
		if id != "saved-1" {
			return nil, convtypes.ErrConversationNotFound
		}
		return &conversations.GetConversationResponse{
			ID: id, CWD: "/remote/saved", Metadata: map[string]any{"profile": "persisted"},
		}, nil
	}}
	link := newRunnerAPITestLink()
	reg, err := s.runnerRegistry.Register(protocol.RegisterParams{
		Host:             protocol.Host{InstanceID: "workspace-rpc"},
		ProtocolVersions: []int{protocol.Version},
		Capabilities:     protocol.RunnerCapabilities{WorkspaceRPC: capable, WorkspaceCWD: true},
		Workspace:        protocol.Workspace{Name: "start", Path: "/remote/start"},
	}, link)
	require.NoError(t, err)
	require.NoError(t, s.runnerRegistry.Heartbeat(reg.RunnerID, reg.ConnectionID, reg.Generation, protocol.HeartbeatParams{
		RunnerID: reg.RunnerID, Generation: reg.Generation, State: protocol.RunnerStateIdle,
	}))
	require.NoError(t, s.runnerRegistry.BindConversation(t.Context(), "saved-1", reg.RunnerID))
	require.NoError(t, s.runnerRegistry.BindConversation(t.Context(), "reserved", reg.RunnerID))
	installation, err := s.webPlugins.Install(webplugins.InstallRequest{
		Trust: true, TrustRunnerRPC: true,
		Manifest: webplugins.Manifest{
			Name: "files", APIVersion: 1,
			RunnerRPC: &webplugins.RunnerRPC{
				Extension: "owner@repo/files", Version: 3, Methods: []string{"files.list"},
			},
		},
		Bundle: []byte("export default function () {}"),
	})
	require.NoError(t, err)
	token, csrf, err := s.authStore.CreateWebSession(t.Context(), "issuer", "person", "User", "",
		[]string{string(RoleUser), string(RoleTerminal)}, time.Hour)
	require.NoError(t, err)
	target := fmt.Sprintf(`"runnerId":%q,"generation":%d`, reg.RunnerID, reg.Generation)
	return runnerRPCFixture{
		server: s, link: link, runnerID: reg.RunnerID, token: token, csrf: csrf,
		path:  pluginAPI + "/files/" + installation.Digest + "/runner-rpc",
		saved: `{"target":{"kind":"saved","conversationId":"saved-1",` + target + `},"method":"files.list","input":{"path":"."}}`,
		draft: `{"target":{"kind":"draft","draftId":"draft-2","cwd":"/remote/draft",` + target + `},"method":"files.list","input":null}`,
	}
}

func (f runnerRPCFixture) request(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, f.path+"?runnerId=spoof&cwd=/spoof&profile=spoof", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	addUserAuthSessionCookies(r, f.token, f.csrf)
	return r
}

func TestWebPluginRunnerRPCTargetAndIdentity(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	var calls []protocol.WorkspaceExtensionCallParams
	f.link.call = func(ctx context.Context, method string, params, result any) error {
		_, bounded := ctx.Deadline()
		assert.True(t, bounded)
		assert.Equal(t, protocol.MethodWorkspaceExtensionCall, method)
		p := params.(protocol.WorkspaceExtensionCallParams)
		calls = append(calls, p)
		assert.Equal(t, "files", p.Plugin)
		assert.Contains(t, f.path, "/"+p.Digest+"/")
		assert.Equal(t, "owner@repo/files", p.Extension)
		assert.Equal(t, 3, p.Version)
		assert.Equal(t, "files.list", p.Method)
		assert.Equal(t, "issuer|person", p.UserID)
		assert.ElementsMatch(t, []string{"user", "terminal"}, p.Roles)
		result.(*protocol.WorkspaceExtensionCallResult).Result = json.RawMessage(`{"file":"<b>"}`)
		return nil
	}
	for _, body := range []string{f.saved, f.draft, strings.Replace(f.draft, "draft-2", "reserved", 1)} {
		w := servePluginRequest(t, f.server, f.request(body), http.StatusOK)
		assert.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		assert.JSONEq(t, `{"result":{"file":"<b>"}}`, w.Body.String())
	}
	require.Len(t, calls, 3)
	assert.Equal(t, "saved-1", calls[0].ConversationID)
	assert.Empty(t, calls[0].DraftID)
	assert.Equal(t, "/remote/saved", calls[0].CWD)
	assert.Equal(t, "persisted", calls[0].Profile)
	assert.JSONEq(t, `{"path":"."}`, string(calls[0].Input))
	assert.Equal(t, "draft-2", calls[1].DraftID)
	assert.Empty(t, calls[1].ConversationID)
	assert.Equal(t, "/remote/draft", calls[1].CWD)
	assert.JSONEq(t, "null", string(calls[1].Input))
	assert.Equal(t, "reserved", calls[2].DraftID)
}

func TestWebPluginRunnerRPCRespectsReservedDraftProfile(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	require.NoError(t, f.server.runnerRegistry.BindConversationWithEnvironmentProfile(t.Context(), "pinned", f.runnerID, "restricted"))
	// Terminal and browser sessions keep their existing runner-only reservation check.
	session := httptest.NewRequest(http.MethodPost, "/?conversationId=pinned&environmentProfile=other", nil)
	target, saved, targetErr := f.server.resolveConversationWorkspaceTarget(session)
	require.Nil(t, targetErr)
	assert.False(t, saved)
	assert.Equal(t, "other", target.EnvironmentProfile)

	for _, tt := range []struct {
		name, draft, selection, want string
		conflict                     bool
	}{
		{"inherit reservation", "pinned", "", "restricted", false},
		{"matching selection", "pinned", `,"environmentProfile":" restricted "`, "restricted", false},
		{"different selection", "pinned", `,"environmentProfile":"other"`, "", true},
		{"explicit default", "pinned", `,"environmentProfile":"default"`, "", true},
		{"explicit blank", "pinned", `,"environmentProfile":""`, "", true},
		{"reserved base", "reserved", `,"environmentProfile":" DEFAULT "`, "", false},
		{"override reserved base", "reserved", `,"environmentProfile":"other"`, "", true},
		{"unreserved", "draft-2", `,"environmentProfile":" other "`, "other", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []protocol.WorkspaceExtensionCallParams
			f.link.call = func(_ context.Context, _ string, params, result any) error {
				calls = append(calls, params.(protocol.WorkspaceExtensionCallParams))
				result.(*protocol.WorkspaceExtensionCallResult).Result = json.RawMessage("true")
				return nil
			}
			body := strings.Replace(f.draft, `"draft-2"`, fmt.Sprintf("%q%s", tt.draft, tt.selection), 1)
			if tt.conflict {
				w := servePluginRequest(t, f.server, f.request(body), http.StatusConflict)
				assert.Contains(t, w.Body.String(), "stale_target")
				assert.Empty(t, calls)
				return
			}
			servePluginRequest(t, f.server, f.request(body), http.StatusOK)
			require.Len(t, calls, 1)
			assert.Equal(t, tt.want, calls[0].EnvironmentProfile)
			assert.Equal(t, tt.draft, calls[0].DraftID)
			assert.Equal(t, "/remote/draft", calls[0].CWD)
		})
	}
}

func TestWebPluginRunnerRPCRejectsOverridesAndStaleBindings(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.link.call = func(context.Context, string, any, any) error {
		t.Fatal("unapproved request reached runner")
		return nil
	}
	for _, test := range []struct {
		from, to string
		status   int
	}{
		{`"input"`, `"userId":"someone","input"`, 400},
		{`"input"`, `"extension":"owner@repo/other","input"`, 400},
		{`"input"`, `"version":3,"input"`, 400},
		{`"input"`, `"input":null,"input"`, 400},
		{`"input":{"path":"."}`, `"Input":{}`, 400},
		{`,"input":{"path":"."}`, ``, 400},
		{`"conversationId"`, `"cwd":"","conversationId"`, 400},
		{`"conversationId"`, `"profile":"override","conversationId"`, 400},
		{`"conversationId"`, `"environmentProfile":"override","conversationId"`, 400},
		{`"conversationId"`, `"draftId":"draft","conversationId"`, 400},
		{`"saved"`, `"draft"`, 400},
		{`"saved"`, `"invalid"`, 400},
		{"saved-1", "deleted", 409},
		{"saved-1", "reserved", 409},
		{"files.list", "files.write", 403},
		{f.runnerID, "", 400},
		{`"generation":1`, `"generation":2`, 409},
		{`"generation":1`, `"generation":0`, 400},
		{`{"path":"."}`, `"` + strings.Repeat("A", maxWebPluginCallBytes) + `"`, 413},
	} {
		body := strings.Replace(f.saved, test.from, test.to, 1)
		require.NotEqual(t, f.saved, body)
		servePluginRequest(t, f.server, f.request(body), test.status)
	}
	servePluginRequest(t, f.server, f.request(strings.Replace(f.draft, "draft-2", "saved-1", 1)), 409)
	r := f.request(f.saved)
	r.URL.Path = pluginAPI + "/files/" + strings.Repeat("0", 64) + "/runner-rpc"
	servePluginRequest(t, f.server, r, 403)
	r = f.request(f.saved)
	r.Header.Set("Origin", "https://another.example")
	servePluginRequest(t, f.server, r, 403)
	r = f.request(f.saved)
	r.Header.Del(webCSRFHeaderName)
	servePluginRequest(t, f.server, r, 403)
	r = f.request(f.saved)
	r.Header.Set("Content-Type", "text/plain")
	servePluginRequest(t, f.server, r, 415)
	r = f.request(f.saved)
	r.Header.Del("Cookie")
	servePluginRequest(t, f.server, r, 401)
	token, csrf, err := f.server.authStore.CreateWebSession(t.Context(), "issuer", "viewer", "Viewer", "",
		[]string{string(RoleUser), string(RoleRunnerAdmin)}, time.Hour)
	require.NoError(t, err)
	addUserAuthSessionCookies(r, token, csrf)
	servePluginRequest(t, f.server, r, 403)
	_, err = f.server.webPlugins.SetEnabled("files", false)
	require.NoError(t, err)
	servePluginRequest(t, f.server, f.request(f.saved), 403)
}

func TestWebPluginRunnerRPCRejectsOlderRunner(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	w := servePluginRequest(t, f.server, f.request(f.saved), 501)
	assert.Contains(t, w.Body.String(), "incompatible")
}

func TestWebPluginRunnerRPCWaitsForFirstHeartbeat(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	link := newRunnerAPITestLink()
	reg, err := f.server.runnerRegistry.Register(protocol.RegisterParams{
		Host:             protocol.Host{InstanceID: "warming-up"},
		ProtocolVersions: []int{protocol.Version},
		Capabilities:     protocol.RunnerCapabilities{WorkspaceRPC: true, WorkspaceCWD: true},
		Workspace:        protocol.Workspace{Name: "start", Path: "/remote/start"},
	}, link)
	require.NoError(t, err)
	body := strings.Replace(f.draft, f.runnerID, reg.RunnerID, 1)
	w := servePluginRequest(t, f.server, f.request(body), http.StatusServiceUnavailable)
	assert.Contains(t, w.Body.String(), `"code":"unavailable"`)
	assert.NotContains(t, w.Body.String(), "install")

	require.NoError(t, f.server.runnerRegistry.Heartbeat(reg.RunnerID, reg.ConnectionID, reg.Generation, protocol.HeartbeatParams{
		RunnerID: reg.RunnerID, Generation: reg.Generation, State: protocol.RunnerStateIdle,
	}))
	link.call = func(_ context.Context, _ string, _, result any) error {
		result.(*protocol.WorkspaceExtensionCallResult).Result = json.RawMessage(`"ready"`)
		return nil
	}
	w = servePluginRequest(t, f.server, f.request(body), http.StatusOK)
	assert.JSONEq(t, `{"result":"ready"}`, w.Body.String())
}

func TestWebPluginRunnerRPCPreservesEmptyResults(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.link.call = func(_ context.Context, _ string, params, result any) error {
		result.(*protocol.WorkspaceExtensionCallResult).Result = params.(protocol.WorkspaceExtensionCallParams).Input
		return nil
	}
	for _, value := range []string{`null`, `""`, `[]`, `{}`, `false`, `0`} {
		body := strings.Replace(f.draft, `"input":null`, `"input":`+value, 1)
		w := servePluginRequest(t, f.server, f.request(body), http.StatusOK)
		assert.JSONEq(t, `{"result":`+value+`}`, w.Body.String(), "input %s", value)
	}
}

func TestWebPluginRunnerRPCSafeReplies(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	for _, tt := range []struct {
		result, err, code string
		status            int
	}{
		{"", "busy", "busy", 429},
		{"", "timeout", "timeout", 504},
		{"", "incompatible", "incompatible", 409},
		{"", "unavailable", "unavailable", 503},
		{"", "private: /runner/password", "failed", 502},
		{"", "", "failed", 502},
		{"invalid JSON", "", "failed", 502},
		{`"` + strings.Repeat("x", maxWebPluginCallBytes-3) + `"`, "", "too_large", 413},
	} {
		f.link.call = func(_ context.Context, _ string, _, result any) error {
			*result.(*protocol.WorkspaceExtensionCallResult) = protocol.WorkspaceExtensionCallResult{
				Result: json.RawMessage(tt.result), Error: tt.err,
			}
			return nil
		}
		w := servePluginRequest(t, f.server, f.request(f.draft), tt.status)
		assert.Contains(t, w.Body.String(), `"code":"`+tt.code+`"`)
		assert.NotContains(t, w.Body.String(), "private")
	}
	f.link.call = func(ctx context.Context, _ string, _, result any) error {
		_, err := f.server.webPlugins.SetEnabled("files", false)
		require.NoError(t, err)
		assert.ErrorIs(t, ctx.Err(), context.Canceled)
		result.(*protocol.WorkspaceExtensionCallResult).Result = json.RawMessage(`"late answer"`)
		return nil
	}
	r := f.request(f.saved)
	r.Header.Del("Cookie")
	r.Header.Set("Authorization", "Bearer admin")
	w := servePluginRequest(t, f.server, r, 503)
	assert.Contains(t, w.Body.String(), "cancelled")
	assert.NotContains(t, w.Body.String(), "late answer")
}
