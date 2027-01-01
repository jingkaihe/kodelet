package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
	reg          protocol.RegisterResult
	calls        []protocol.WorkspaceExtensionCallParams
	reply        protocol.WorkspaceExtensionCallResult
	path         string
	draft, saved string
	token, csrf  string
}

func newRunnerRPCFixture(t *testing.T, capable bool) *runnerRPCFixture {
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
		Capabilities:     protocol.RunnerCapabilities{WorkspaceRPC: capable, WorkspaceRPCWorkers: capable, WorkspaceCWD: true},
		Workspace:        protocol.Workspace{Name: "start", Path: "/remote/start"},
	}, link)
	require.NoError(t, err)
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
	f := &runnerRPCFixture{
		server: s, link: link, reg: reg, token: token, csrf: csrf,
		path:  pluginAPI + "/files/" + installation.Digest + "/runner-rpc",
		saved: `{"target":{"kind":"saved","conversationId":"saved-1",` + target + `},"method":"files.list","input":{"path":"."}}`,
		draft: `{"target":{"kind":"draft","draftId":"draft-2","cwd":"/remote/draft",` + target + `},"method":"files.list","input":null}`,
	}
	f.reply.Result = json.RawMessage(`{"file":"<b>"}`)
	link.call = func(ctx context.Context, method string, params, result any) error {
		_, bounded := ctx.Deadline()
		assert.True(t, bounded)
		assert.Equal(t, protocol.MethodWorkspaceExtensionCall, method)
		f.calls = append(f.calls, params.(protocol.WorkspaceExtensionCallParams))
		*result.(*protocol.WorkspaceExtensionCallResult) = f.reply
		return nil
	}
	return f
}

func (f *runnerRPCFixture) heartbeat(t *testing.T) {
	t.Helper()
	reg := f.reg
	require.NoError(t, f.server.runnerRegistry.Heartbeat(reg.RunnerID, reg.ConnectionID, reg.Generation, protocol.HeartbeatParams{
		RunnerID: reg.RunnerID, Generation: reg.Generation, State: protocol.RunnerStateIdle,
	}))
}

func (f *runnerRPCFixture) request(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, f.path+"?runnerId=spoof&cwd=/spoof&profile=spoof", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	addUserAuthSessionCookies(r, f.token, f.csrf)
	return r
}

// Use the direct RPC fixture's exact targets and credentials, changing only
// the browser method and the installed service.
func (f *runnerRPCFixture) withService(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	endpoint, err := webplugins.NewHTTPService(server.URL, "service-token")
	require.NoError(t, err)
	f.server.config.WebPluginServicesEnabled = true
	f.server.webPluginServices.HTTP = map[string]webplugins.HTTPService{"files": endpoint}
	installed, err := f.server.webPlugins.List()
	require.NoError(t, err)
	upload := webplugins.InstallRequest{Manifest: installed[0].Manifest, Bundle: []byte("// review")}
	upload.Manifest.Service = &webplugins.ServiceConfig{Transport: "http"}
	upload.Approve()
	p, err := f.server.webPlugins.Install(upload)
	require.NoError(t, err)
	f.path = pluginAPI + "/files/" + p.Digest + "/rpc"
	for _, body := range []*string{&f.saved, &f.draft} {
		*body = strings.Replace(*body, `"method":"files.list","input"`, `"method":"review","params"`, 1)
	}
	f.heartbeat(t)
}

func TestWebPluginServiceRunnerHTTP(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	var posts atomic.Int32
	f.withService(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		assert.Equal(t, "Bearer service-token", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		var msg struct {
			ID, Method            string
			Params, Result, Error json.RawMessage
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&msg)) {
			return
		}
		parent, seq, _ := strings.Cut(msg.ID, ":")
		const next = `{"jsonrpc":"2.0","id":"%s:%d","method":"rpc.runner.call","params":{"method":%q,"input":{"path":"src"}}}`
		switch seq {
		case "":
			assert.Equal(t, "review", msg.Method)
			var args struct {
				Context json.RawMessage
			}
			assert.NoError(t, json.Unmarshal(msg.Params, &args))
			assert.JSONEq(t, `{"plugin":"files","userId":"issuer|person","roles":["user","terminal"],"runner":true,"runnerConcurrency":4}`, string(args.Context))
			fmt.Fprintf(w, next, parent, 1, "files.write")
		case "1":
			assert.JSONEq(t, `{"code":-32000,"message":"forbidden"}`, string(msg.Error))
			fmt.Fprintf(w, next, parent, 2, "files.list")
		case "2":
			assert.JSONEq(t, `{"file":"<b>"}`, string(msg.Result))
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"result":{"reviewed":true}}`, parent)
		default:
			t.Errorf("unexpected service message: %s", msg.ID)
		}
	})
	for _, body := range []string{f.saved, f.draft} {
		res := servePluginRequest(t, f.server, f.request(body), http.StatusOK)
		assert.JSONEq(t, `{"result":{"reviewed":true}}`, res.Body.String())
	}
	assert.EqualValues(t, 6, posts.Load())
	require.Len(t, f.calls, 2)
	assert.Equal(t, "saved-1", f.calls[0].ConversationID)
	assert.Equal(t, "/remote/saved", f.calls[0].CWD)
	assert.Equal(t, "persisted", f.calls[0].Profile)
	assert.Equal(t, "draft-2", f.calls[1].DraftID)
	assert.Equal(t, "/remote/draft", f.calls[1].CWD)
	for _, p := range f.calls {
		assert.Equal(t, "issuer|person", p.UserID)
		assert.Contains(t, f.path, "/"+p.Digest+"/")
		assert.Equal(t, "owner@repo/files", p.Extension)
		assert.Equal(t, 3, p.Version)
		assert.Equal(t, "files.list", p.Method)
		assert.JSONEq(t, `{"path":"src"}`, string(p.Input))
	}
}

func TestWebPluginServiceRunnerHTTPBatch(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	started := make(chan struct{})
	var count atomic.Int32
	f.link.call = func(ctx context.Context, method string, params, result any) error {
		p := params.(protocol.WorkspaceExtensionCallParams)
		assert.Equal(t, protocol.MethodWorkspaceExtensionCall, method)
		assert.Equal(t, "/remote/saved", p.CWD)
		assert.Equal(t, fmt.Sprint(p.Worker), string(p.Input))
		if count.Add(1) == 2 {
			close(started)
		}
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Error("runner calls did not overlap")
			return context.DeadlineExceeded
		}
		*result.(*protocol.WorkspaceExtensionCallResult) = protocol.WorkspaceExtensionCallResult{Result: p.Input}
		return nil
	}
	ids := make(chan string, 1)
	f.withService(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer service-token", r.Header.Get("Authorization"))
		if len(ids) == 0 {
			var msg struct{ ID string }
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&msg))
			ids <- msg.ID
			fmt.Fprintf(w, `[
				{"jsonrpc":"2.0","id":"%[1]s:1","method":"rpc.runner.call","params":{"method":"files.list","input":0}},
				{"jsonrpc":"2.0","id":"%[1]s:2","method":"rpc.runner.call","params":{"method":"files.list","input":1}},
				{"jsonrpc":"2.0","id":"%[1]s:3","method":"rpc.runner.call","params":{"method":"files.write","input":2}}
			]`, msg.ID)
			return
		}
		parent := <-ids
		var batch json.RawMessage
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&batch))
		assert.JSONEq(t, fmt.Sprintf(`[
			{"jsonrpc":"2.0","id":"%[1]s:1","result":0},
			{"jsonrpc":"2.0","id":"%[1]s:2","result":1},
			{"jsonrpc":"2.0","id":"%[1]s:3","error":{"code":-32000,"message":"forbidden"}}
		]`, parent), string(batch))
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"result":true}`, parent)
	})
	res := servePluginRequest(t, f.server, f.request(f.saved), http.StatusOK)
	assert.JSONEq(t, `{"result":true}`, res.Body.String())
}

func TestWebPluginServiceRunnerAdmission(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.withService(t, func(_ http.ResponseWriter, _ *http.Request) { t.Error("unauthorized request reached service") })
	r := f.request(f.saved)
	token, csrf, err := f.server.authStore.CreateWebSession(t.Context(), "issuer", "viewer", "Viewer", "",
		[]string{string(RoleUser), string(RoleRunnerAdmin)}, time.Hour)
	require.NoError(t, err)
	r.Header.Del("Cookie")
	addUserAuthSessionCookies(r, token, csrf)
	servePluginRequest(t, f.server, r, 403)
	servePluginRequest(t, f.server, f.request(strings.Replace(f.saved, `"saved"`, `"saved","cwd":"override"`, 1)), 400)
	servePluginRequest(t, f.server, f.request(strings.Replace(f.saved, "saved-1", "deleted", 1)), 409)
	servePluginRequest(t, f.server, f.request(strings.Replace(f.draft, "draft-2", "saved-1", 1)), 409)
	upload := webplugins.InstallRequest{
		Manifest: webplugins.Manifest{Name: "files", APIVersion: 1, Service: &webplugins.ServiceConfig{Transport: "http"}},
		Bundle:   []byte("// service alone"),
	}
	upload.Approve()
	p, err := f.server.webPlugins.Install(upload)
	require.NoError(t, err)
	servePluginRequest(t, f.server, f.request(f.saved), 403) // retired digest
	f.path = pluginAPI + "/files/" + p.Digest + "/rpc"
	servePluginRequest(t, f.server, f.request(f.saved), 403) // no binding
	assert.Empty(t, f.calls)
}

func TestWebPluginServiceRunnerNeverFollowsWorkspaceChanges(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.withService(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID            string
			Error, Result json.RawMessage
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		parent, seq, _ := strings.Cut(req.ID, ":")
		if seq != "" {
			assert.Nil(t, req.Result)
			assert.JSONEq(t, `{"code":-32000,"message":"stale_target"}`, string(req.Error))
		}
		if seq == "2" {
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"result":"old workspace"}`, parent)
			return
		}
		n := 1
		if seq == "1" {
			n++
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":"%s:%d","method":"rpc.runner.call","params":{"method":"files.list","input":{}}}`, parent, n)
	})
	call := f.link.call
	f.link.call = func(ctx context.Context, method string, params, result any) error {
		f.server.conversationService = &mockConversationService{getFunc: func(context.Context, string) (*conversations.GetConversationResponse, error) {
			return &conversations.GetConversationResponse{ID: "saved-1", CWD: "/other"}, nil
		}}
		return call(ctx, method, params, result)
	}
	w := servePluginRequest(t, f.server, f.request(f.saved), http.StatusConflict)
	assert.Contains(t, w.Body.String(), "stale_target")
	assert.NotContains(t, w.Body.String(), "old workspace")
	assert.Len(t, f.calls, 1, "the second call must not reach the changed workspace")
}

func TestWebPluginServiceRunnerRetirement(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.withService(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID string }
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.NotContains(t, req.ID, ":", "late result reached the service")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":"%s:1","method":"rpc.runner.call","params":{"method":"files.list","input":{}}}`, req.ID)
	})
	f.link.call = func(ctx context.Context, _ string, _, result any) error {
		_, err := f.server.webPlugins.SetEnabled("files", false)
		require.NoError(t, err)
		assert.ErrorIs(t, ctx.Err(), context.Canceled)
		result.(*protocol.WorkspaceExtensionCallResult).Result = json.RawMessage(`"late answer"`)
		return nil
	}
	res := servePluginRequest(t, f.server, f.request(f.saved), http.StatusServiceUnavailable)
	assert.NotContains(t, res.Body.String(), "late answer")
}

func TestWebPluginRunnerRPCTargetAndIdentity(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.heartbeat(t)
	for _, body := range []string{f.saved, f.draft, strings.Replace(f.draft, "draft-2", "reserved", 1)} {
		w := servePluginRequest(t, f.server, f.request(body), http.StatusOK)
		assert.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		assert.JSONEq(t, `{"result":{"file":"<b>"}}`, w.Body.String())
	}
	calls := f.calls
	require.Len(t, calls, 3)
	for _, p := range calls {
		assert.Equal(t, "files", p.Plugin)
		assert.Contains(t, f.path, "/"+p.Digest+"/")
		assert.Equal(t, "owner@repo/files", p.Extension)
		assert.Equal(t, 3, p.Version)
		assert.Equal(t, "files.list", p.Method)
		assert.Equal(t, "issuer|person", p.UserID)
		assert.ElementsMatch(t, []string{"user", "terminal"}, p.Roles)
	}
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
	f.heartbeat(t)
	require.NoError(t, f.server.runnerRegistry.BindConversationWithEnvironmentProfile(t.Context(), "pinned", f.reg.RunnerID, "restricted"))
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
			f.calls = nil
			body := strings.Replace(f.draft, `"draft-2"`, fmt.Sprintf("%q%s", tt.draft, tt.selection), 1)
			if tt.conflict {
				w := servePluginRequest(t, f.server, f.request(body), http.StatusConflict)
				assert.Contains(t, w.Body.String(), "stale_target")
				assert.Empty(t, f.calls)
				return
			}
			servePluginRequest(t, f.server, f.request(body), http.StatusOK)
			require.Len(t, f.calls, 1)
			assert.Equal(t, tt.want, f.calls[0].EnvironmentProfile)
			assert.Equal(t, tt.draft, f.calls[0].DraftID)
			assert.Equal(t, "/remote/draft", f.calls[0].CWD)
		})
	}
}

func TestWebPluginRunnerRPCRejectsOverridesAndStaleBindings(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.heartbeat(t)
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
		{`"conversationId"`, `"environmentProfile":null,"conversationId"`, 400},
		{`"conversationId"`, `"profile":"override","conversationId"`, 400},
		{`"conversationId"`, `"environmentProfile":"override","conversationId"`, 400},
		{`"conversationId"`, `"draftId":"draft","conversationId"`, 400},
		{`"saved"`, `"draft"`, 400},
		{`"saved"`, `"invalid"`, 400},
		{"saved-1", "deleted", 409},
		{"saved-1", "reserved", 409},
		{"files.list", "files.write", 403},
		{f.reg.RunnerID, "", 400},
		{`"generation":1`, `"generation":2`, 409},
		{`"generation":1`, `"generation":0`, 400},
		{`{"path":"."}`, `"` + strings.Repeat("A", maxWebPluginCallBytes) + `"`, 413},
	} {
		body := strings.Replace(f.saved, test.from, test.to, 1)
		require.NotEqual(t, f.saved, body)
		servePluginRequest(t, f.server, f.request(body), test.status)
	}
	servePluginRequest(t, f.server, f.request(strings.Replace(f.draft, `"draftId"`, `"conversationId":null,"draftId"`, 1)), 400)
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
	assert.Empty(t, f.calls, "unapproved request reached runner")
}

func TestWebPluginRunnerRPCRejectsOlderRunner(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	f.heartbeat(t)
	w := servePluginRequest(t, f.server, f.request(f.saved), 501)
	assert.Contains(t, w.Body.String(), "incompatible")
}

func TestWebPluginRunnerRPCWaitsForFirstHeartbeat(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	w := servePluginRequest(t, f.server, f.request(f.draft), http.StatusServiceUnavailable)
	assert.Contains(t, w.Body.String(), `"code":"unavailable"`)
	assert.NotContains(t, w.Body.String(), "install")
	assert.Empty(t, f.calls)

	f.heartbeat(t)
	f.reply.Result = json.RawMessage(`"ready"`)
	w = servePluginRequest(t, f.server, f.request(f.draft), http.StatusOK)
	assert.JSONEq(t, `{"result":"ready"}`, w.Body.String())
}

func TestWebPluginRunnerRPCPreservesEmptyResults(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.heartbeat(t)
	for i, value := range []string{`null`, `""`, `[]`, `{}`, `false`, `0`} {
		f.reply.Result = json.RawMessage(value)
		body := strings.Replace(f.draft, `"input":null`, `"input":`+value, 1)
		w := servePluginRequest(t, f.server, f.request(body), http.StatusOK)
		require.Len(t, f.calls, i+1)
		assert.JSONEq(t, value, string(f.calls[i].Input))
		assert.JSONEq(t, `{"result":`+value+`}`, w.Body.String(), "input %s", value)
	}
}

func TestWebPluginRunnerRPCSafeReplies(t *testing.T) {
	f := newRunnerRPCFixture(t, true)
	f.heartbeat(t)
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
		f.reply = protocol.WorkspaceExtensionCallResult{Result: json.RawMessage(tt.result), Error: tt.err}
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
