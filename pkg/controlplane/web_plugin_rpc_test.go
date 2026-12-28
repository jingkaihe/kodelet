package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebPluginServiceAdmission(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("KODELET_ALLOW_WEB_PLUGIN_SERVICES", "")
	server := &Server{router: mux.NewRouter(), config: &ServerConfig{AuthToken: "admin"}}
	server.setupRoutes()
	install := func(check func(*http.Request), status int) {
		t.Helper()
		body := `{"trust":true,"trustService":true,"manifest":{"name":"worker","apiVersion":1,"service":{"transport":"stdio","command":"example-program","args":["private-argument"]}},"bundle":"Ly8="}`
		r := httptest.NewRequest("POST", adminPluginAPI, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer admin")
		if check != nil {
			check(r)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
	}
	install(nil, http.StatusForbidden)
	t.Setenv("KODELET_ALLOW_WEB_PLUGIN_SERVICES", "1")
	install(func(r *http.Request) {
		r.Header.Del("Authorization")
		r.AddCookie(&http.Cookie{Name: webUIAuthCookieName, Value: "admin"})
	}, http.StatusForbidden)
	install(func(r *http.Request) { r.Header.Set("Origin", "http://example.com") }, http.StatusForbidden)
	server.config.WebAuthMode = WebAuthModeNone
	install(nil, http.StatusForbidden)
	server.config.WebAuthMode = WebAuthModeToken
	install(nil, http.StatusOK)
	list := func() string {
		r := httptest.NewRequest("GET", pluginAPI, nil)
		r.Header.Set("Authorization", "Bearer admin")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
	public := list()
	assert.Contains(t, public, `"service":true`)
	assert.NotContains(t, public, "example-program")
	assert.NotContains(t, public, "private-argument")
	t.Setenv("KODELET_ALLOW_WEB_PLUGIN_SERVICES", "")
	assert.JSONEq(t, `{"plugins":[]}`, list())
}

func TestWebPluginServiceCalls(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("KODELET_ALLOW_WEB_PLUGIN_SERVICES", "1")
	store, _ := newAuthStoreTest(t)
	s := &Server{
		router: mux.NewRouter(), projects: projects.NewStore(store.db), authStore: store,
		config: &ServerConfig{WebAuthMode: WebAuthModeOIDC},
	}
	s.setupRoutes()
	t.Cleanup(s.webPluginServices.Close)
	project, err := s.projects.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Sky"}})
	require.NoError(t, err)
	var calls atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "Bearer plugin-only", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Empty(t, r.Header.Get(webCSRFHeaderName))
		var req struct {
			ID     string          `json:"id"`
			Params json.RawMessage `json:"params"`
			Method string          `json:"method"`
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "whoami":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"result":%s}`, req.ID, req.Params)
		case "conflict":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"error":{"code":-32009,"message":"reopen"}}`, req.ID)
		default:
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%q,"error":{"code":-32603,"message":"private detail"}}`, req.ID)
		}
	}))
	t.Cleanup(service.Close)
	t.Setenv("KODELET_WEB_SERVICE_ECHO_URL", service.URL)
	t.Setenv("KODELET_WEB_SERVICE_ECHO_TOKEN", "plugin-only")
	install := webplugins.InstallRequest{
		Manifest: webplugins.Manifest{Name: "echo", APIVersion: 1, Service: &webplugins.ServiceConfig{Transport: "http"}},
		Bundle:   []byte("// demo"), Trust: true, TrustService: true,
	}
	installed, err := s.webPlugins.Install(install)
	require.NoError(t, err)
	path := pluginAPI + "/echo/" + installed.Digest + "/rpc"
	call := func(subject, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://example.com")
		if subject != "" {
			token, csrf, err := store.CreateWebSession(t.Context(), "issuer", subject, "User", "", []string{string(RoleUser)}, time.Hour)
			require.NoError(t, err)
			r.AddCookie(&http.Cookie{Name: webSessionCookieName, Value: token})
			if subject != "missing-csrf" {
				r.Header.Set(webCSRFHeaderName, csrf)
				r.AddCookie(&http.Cookie{Name: webCSRFCookieName, Value: csrf})
			}
			if subject == "cross-origin" {
				r.Header.Set("Origin", "http://example.com:1234")
			}
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	const body = `{"method":"whoami"}`
	call("", body, http.StatusUnauthorized)
	call("missing-csrf", body, http.StatusForbidden)
	call("cross-origin", body, http.StatusForbidden)
	call("anne", `{"method":"whoami","projectId":"missing"}`, http.StatusNotFound)
	for _, bad := range []string{
		`{"method":"whoami","context":{"userId":"fake"}}`, `{"method":"rpc.fake"}`,
		`{"method":"a","method":"b"}`, `{"method":"../admin"}`, body + body,
	} {
		call("anne", bad, http.StatusBadRequest)
	}
	call("anne", strings.Repeat(" ", maxWebPluginCallBytes+1), http.StatusRequestEntityTooLarge)
	assert.Zero(t, calls.Load())
	response := call("anne", fmt.Sprintf(`{"method":"whoami","params":{"userId":"fake"},"projectId":%q}`, project.ID), http.StatusOK)
	assert.JSONEq(t, fmt.Sprintf(`{"result":{"input":{"userId":"fake"},"context":{"userId":"issuer|anne","roles":["user"],"plugin":"echo","projectId":%q}}}`, project.ID), response)
	assert.JSONEq(t, `{"result":{"input":{},"context":{"userId":"issuer|bob","roles":["user"],"plugin":"echo"}}}`, call("bob", body, http.StatusOK))
	assert.Contains(t, call("anne", `{"method":"conflict"}`, http.StatusConflict), "reopen")
	assert.NotContains(t, call("anne", `{"method":"internal"}`, http.StatusBadGateway), "private detail")
	install.Bundle = []byte("// next")
	next, err := s.webPlugins.Install(install)
	require.NoError(t, err)
	call("anne", body, http.StatusNotFound)
	path = pluginAPI + "/echo/" + next.Digest + "/rpc"
	_, err = s.webPlugins.Disable("echo")
	require.NoError(t, err)
	call("anne", body, http.StatusNotFound)
	assert.Equal(t, int32(4), calls.Load())
}
