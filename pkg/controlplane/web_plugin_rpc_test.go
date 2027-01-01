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

	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pluginInstallRequest(body string) *http.Request {
	r := httptest.NewRequest("POST", adminPluginAPI, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer admin")
	return r
}

func publicPluginList(t *testing.T, s *Server) string {
	t.Helper()
	r := httptest.NewRequest("GET", pluginAPI, nil)
	r.Header.Set("Authorization", "Bearer admin")
	return servePluginRequest(t, s, r, http.StatusOK).Body.String()
}

// Services and runner bindings both require explicit approval from an
// authenticated administrator outside the browser.
func installWithRPCAdmissionChecks(t *testing.T, s *Server, body string) string {
	t.Helper()
	r := pluginInstallRequest(body)
	r.Header.Del("Authorization")
	r.AddCookie(&http.Cookie{Name: webUIAuthCookieName, Value: "admin"})
	servePluginRequest(t, s, r, http.StatusForbidden)
	r = pluginInstallRequest(body)
	r.Header.Set("Origin", "http://example.com")
	servePluginRequest(t, s, r, http.StatusForbidden)
	r = pluginInstallRequest(body)
	r.Header.Set("Authorization", "Token admin")
	servePluginRequest(t, s, r, http.StatusForbidden)

	s.config.WebAuthMode = WebAuthModeNone
	servePluginRequest(t, s, pluginInstallRequest(body), http.StatusForbidden)
	installed, err := s.webPlugins.List()
	require.NoError(t, err)
	assert.Empty(t, installed, "a rejected installation must not be persisted")

	s.config.WebAuthMode = WebAuthModeToken
	servePluginRequest(t, s, pluginInstallRequest(body), http.StatusOK)
	return publicPluginList(t, s)
}

func TestWebPluginRunnerRPCAdmission(t *testing.T) {
	server := newWebPluginTestServer(t, &ServerConfig{AuthToken: "admin"})
	const body = `{
		"trust":true,"trustRunnerRpc":true,
		"manifest":{"name":"files","apiVersion":1,
		  "runnerRpc":{"extension":"org@repo/files","version":1,"methods":["files.list"]}},
		"bundle":"Ly8="
	}`
	unapproved := strings.Replace(body, `"trustRunnerRpc":true,`, "", 1)
	servePluginRequest(t, server, pluginInstallRequest(unapproved), http.StatusBadRequest)
	public := installWithRPCAdmissionChecks(t, server, body) // No service or service opt-in.
	assert.Contains(t, public, `"runnerRpc":true`)
	assert.NotContains(t, public, "org@repo")
	assert.NotContains(t, public, "files.list")

	disabled, err := server.webPlugins.SetEnabled("files", false)
	require.NoError(t, err)
	server.config.WebAuthMode = WebAuthModeNone
	replacement := strings.Replace(body, "files.list", "files.write", 1)
	servePluginRequest(t, server, pluginInstallRequest(replacement), http.StatusForbidden)
	enable := httptest.NewRequest("POST", adminPluginAPI+"/files/enable", strings.NewReader("{}"))
	enable.Header.Set("Content-Type", "application/json")
	servePluginRequest(t, server, enable, http.StatusForbidden)
	installed, err := server.webPlugins.List()
	require.NoError(t, err)
	assert.Equal(t, []webplugins.Installation{disabled}, installed, "denied replacement and enable must preserve the disabled installation")
}

func TestWebPluginServiceAdmission(t *testing.T) {
	t.Setenv("KODELET_ALLOW_WEB_PLUGIN_SERVICES", "1") // Legacy environment settings cannot enable services.
	server := newWebPluginTestServer(t, &ServerConfig{AuthToken: "admin"})
	const body = `{"trust":true,"trustService":true,"manifest":{"name":"worker","apiVersion":1,"service":{"transport":"stdio","command":"example-program","args":["private-argument"]}},"bundle":"Ly8="}`
	servePluginRequest(t, server, pluginInstallRequest(body), http.StatusForbidden)
	server.config.WebPluginServicesEnabled = true
	public := installWithRPCAdmissionChecks(t, server, body)
	assert.Contains(t, public, `"service":true`)
	assert.NotContains(t, public, "example-program")
	assert.NotContains(t, public, "private-argument")

	// A browser session may switch an approved service off and on again, but not
	// while the daemon refuses services.
	set := func(action string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", adminPluginAPI+"/worker/"+action, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: webUIAuthCookieName, Value: "admin"})
		servePluginRequest(t, server, r, status)
	}
	set("disable", http.StatusOK)
	assert.JSONEq(t, `{"plugins":[]}`, publicPluginList(t, server))
	set("enable", http.StatusOK)
	assert.Equal(t, public, publicPluginList(t, server))
	server.config.WebPluginServicesEnabled = false
	assert.JSONEq(t, `{"plugins":[]}`, publicPluginList(t, server))
	set("enable", http.StatusForbidden)
	set("disable", http.StatusOK)
}

func TestWebPluginHTTPRequiresConfiguredEndpoint(t *testing.T) {
	s := newWebPluginTestServer(t, &ServerConfig{AuthToken: "admin", WebPluginServicesEnabled: true})
	const body = `{"trust":true,"trustService":true,"manifest":{"name":"notes","apiVersion":1,"service":{"transport":"http"}},"bundle":"Ly8="}`
	servePluginRequest(t, s, pluginInstallRequest(body), http.StatusBadRequest)
	endpoint, err := webplugins.NewHTTPService("https://example.org", "service-only")
	require.NoError(t, err)
	s.webPluginServices.HTTP = map[string]webplugins.HTTPService{"notes": endpoint}
	servePluginRequest(t, s, pluginInstallRequest(body), http.StatusOK)
	public := publicPluginList(t, s)
	assert.Contains(t, public, `"service":true`)
	assert.NotContains(t, public, "example.org")
	assert.NotContains(t, public, "service-only")
	s.webPluginServices.HTTP = nil
	assert.JSONEq(t, `{"plugins":[]}`, publicPluginList(t, s))
}

func TestWebPluginServiceCalls(t *testing.T) {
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
	endpoint, err := webplugins.NewHTTPService(service.URL, "plugin-only")
	require.NoError(t, err)
	s := newWebPluginTestServer(t, &ServerConfig{
		WebAuthMode:              WebAuthModeOIDC,
		WebPluginServicesEnabled: true,
		WebPluginHTTP:            map[string]webplugins.HTTPService{"echo": endpoint},
	})
	project, err := s.projects.Create(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Sky"}})
	require.NoError(t, err)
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
			token, csrf, err := s.authStore.CreateWebSession(t.Context(), "issuer", subject, "User", "", []string{string(RoleUser)}, time.Hour)
			require.NoError(t, err)
			if subject == "missing-csrf" {
				r.AddCookie(&http.Cookie{Name: webSessionCookieName, Value: token})
			} else {
				addUserAuthSessionCookies(r, token, csrf)
			}
			if subject == "cross-origin" {
				r.Header.Set("Origin", "http://example.com:1234")
			}
		}
		return servePluginRequest(t, s, r, status).Body.String()
	}
	const body = `{"method":"whoami"}`
	s.config.WebPluginServicesEnabled = false
	call("anne", body, http.StatusForbidden)
	s.config.WebPluginServicesEnabled = true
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
	_, err = s.webPlugins.SetEnabled("echo", false)
	require.NoError(t, err)
	call("anne", body, http.StatusNotFound)
	assert.Equal(t, int32(4), calls.Load())
}
