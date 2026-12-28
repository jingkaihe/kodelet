package controlplane

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pluginAPI      = `/api/web-plugins`
	adminPluginAPI = `/api/admin/web-plugins`
)

func pluginUpload(name, bundle string) string {
	return fmt.Sprintf(`{"trust":true,"manifest":{"name":%q,"apiVersion":1},"bundle":%q}`,
		name, base64.StdEncoding.EncodeToString([]byte(bundle)))
}

func newWebPluginTestServer(t *testing.T, config *ServerConfig) *Server {
	t.Helper()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	server := &Server{
		router:            mux.NewRouter(),
		config:            config,
		webPluginServices: webplugins.Services{HTTP: config.WebPluginHTTP},
	}
	if config.WebAuthMode == WebAuthModeOIDC {
		server.authStore, _ = newAuthStoreTest(t)
		server.projects = projects.NewStore(server.authStore.db)
	}
	server.setupRoutes()
	t.Cleanup(server.webPluginServices.Close)
	return server
}

func servePluginRequest(t *testing.T, server *Server, r *http.Request, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	server.ServeHTTP(w, r)
	require.Equal(t, status, w.Code, "%s %s: %s", r.Method, r.URL.Path, w.Body)
	return w
}

func TestWebPluginRoutes(t *testing.T) {
	server := newWebPluginTestServer(t, &ServerConfig{WebAuthMode: WebAuthModeOIDC, AuthToken: "test-admin"})
	token, csrf, err := server.authStore.CreateWebSession(t.Context(), "issuer", "subject", "User", "",
		[]string{string(RoleUser), string(RoleRunnerAdmin)}, time.Hour)
	require.NoError(t, err)
	runnerOnly, _, err := server.authStore.CreateWebSession(t.Context(), "issuer", "runner-only", "Runner admin", "",
		[]string{string(RoleRunnerAdmin)}, time.Hour)
	require.NoError(t, err)
	request := func(role, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		switch role {
		case "admin":
			r.Header.Set("Authorization", "Bearer test-admin")
		case "runner-only":
			r.AddCookie(&http.Cookie{Name: webSessionCookieName, Value: runnerOnly})
		case "user":
			addUserAuthSessionCookies(r, token, csrf)
		}
		return servePluginRequest(t, server, r, status)
	}
	const source = "export const label = '£';\r\n// exact bytes\n"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	url := pluginAPI + "/budget/" + digest + ".js"
	upload := pluginUpload("budget", source)
	disable := adminPluginAPI + "/budget/disable"
	for _, route := range []struct{ method, path, body string }{
		{"GET", adminPluginAPI, ""},
		{"POST", adminPluginAPI, upload},
		{"POST", disable, "{}"},
		{"POST", adminPluginAPI + "/budget/uninstall", "{}"},
	} {
		request("", route.method, route.path, route.body, http.StatusUnauthorized)
		w := request("user", route.method, route.path, route.body, http.StatusForbidden)
		assert.Contains(t, w.Body.String(), "insufficient permissions") // not a CSRF failure
	}
	request("", "GET", pluginAPI, "", http.StatusUnauthorized)
	request("", "GET", url, "", http.StatusUnauthorized)
	request("runner-only", "GET", pluginAPI, "", http.StatusForbidden)
	request("runner-only", "GET", url, "", http.StatusForbidden)
	request("admin", "POST", disable, "{}", http.StatusNotFound)
	list := request("user", "GET", pluginAPI, "", http.StatusOK)
	assert.JSONEq(t, `{"plugins":[]}`, list.Body.String())
	assert.Contains(t, list.Header().Get("Cache-Control"), "no-cache")

	installed := request("admin", "POST", adminPluginAPI, upload, http.StatusOK)
	assert.JSONEq(t, fmt.Sprintf(`{"name":"budget","apiVersion":1,"digest":%q,"enabled":true}`, digest), installed.Body.String())
	request("admin", "POST", adminPluginAPI, pluginUpload("a-1", source), http.StatusOK)
	list = request("user", "GET", pluginAPI, "", http.StatusOK)
	assert.JSONEq(t, fmt.Sprintf(`{"plugins":[
		{"name":"a-1","apiVersion":1,"digest":%[1]q},
		{"name":"budget","apiVersion":1,"digest":%[1]q}]}`, digest), list.Body.String())
	js := request("user", "GET", url, "", http.StatusOK)
	assert.Equal(t, "application/javascript", js.Header().Get("Content-Type"))
	assert.Equal(t, "nosniff", js.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, js.Header().Get("Cache-Control"), "no-store")
	assert.Equal(t, source, js.Body.String())
	request("user", "GET", strings.Replace(url, digest, strings.ToUpper(digest), 1), "", http.StatusNotFound)
	request("user", "GET", strings.Replace(url, "budget", "unknown", 1), "", http.StatusNotFound)

	request("admin", "POST", disable, "{}", http.StatusOK)
	request("admin", "POST", disable, "{}", http.StatusOK)
	request("user", "GET", url, "", http.StatusNotFound)
	request("admin", "GET", url, "", http.StatusNotFound)
	list = request("admin", "GET", pluginAPI, "", http.StatusOK)
	assert.JSONEq(t, fmt.Sprintf(`{"plugins":[{"name":"a-1","apiVersion":1,"digest":%q}]}`, digest), list.Body.String())
	adminList := request("admin", "GET", adminPluginAPI, "", http.StatusOK)
	assert.JSONEq(t, fmt.Sprintf(`{"plugins":[
		{"name":"a-1","apiVersion":1,"digest":%[1]q,"enabled":true},
		{"name":"budget","apiVersion":1,"digest":%[1]q,"enabled":false}]}`, digest), adminList.Body.String())

	// Reinstall enables the same name, then a live update invalidates its old URL.
	request("admin", "POST", adminPluginAPI, upload, http.StatusOK)
	request("user", "GET", url, "", http.StatusOK)
	const updated = "export default 42;"
	request("admin", "POST", adminPluginAPI, pluginUpload("budget", updated), http.StatusOK)
	request("user", "GET", url, "", http.StatusNotFound)
	newURL := fmt.Sprintf("%s/budget/%x.js", pluginAPI, sha256.Sum256([]byte(updated)))
	assert.Equal(t, updated, request("user", "GET", newURL, "", http.StatusOK).Body.String())
	request("user", "GET", strings.Replace(url, "budget", "a-1", 1), "", http.StatusOK)
}

func TestWebPluginUninstallRoute(t *testing.T) {
	server := newWebPluginTestServer(t, &ServerConfig{AuthToken: "test-admin"})
	uninstall := func(name, body, contentType string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", adminPluginAPI+"/"+name+"/uninstall", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test-admin")
		r.Header.Set("Content-Type", contentType)
		return servePluginRequest(t, server, r, status).Body.String()
	}
	const contentType = "application/json"
	install := func() string {
		t.Helper()
		p, err := server.webPlugins.Install(webplugins.InstallRequest{
			Manifest: webplugins.Manifest{Name: "budget", APIVersion: 1, Service: &webplugins.ServiceConfig{Transport: "stdio", Command: "unused"}},
			Bundle:   []byte("// OK"), Trust: true, TrustService: true,
		})
		require.NoError(t, err)
		_, _, data, err := server.webPlugins.ResolveService(p.Name, p.Digest)
		require.NoError(t, err)
		return data
	}
	uninstall("budget", "{}", contentType, http.StatusNotFound)
	uninstall("budget", `{"purge":true}`, contentType, http.StatusNotFound)
	data := install()
	uninstall("budget", "{}", "text/plain", http.StatusUnsupportedMediaType)
	for _, bad := range []string{"", `{"purge":"yes"}`, `{"force":true}`} {
		uninstall("budget", bad, contentType, http.StatusBadRequest)
	}
	uninstall("Bad_Name", `{"purge":true}`, contentType, http.StatusBadRequest)
	plugins, err := server.webPlugins.List()
	require.NoError(t, err)
	require.Len(t, plugins, 1, "rejected requests change nothing")

	assert.JSONEq(t, `{"name":"budget","uninstalled":true,"data":"kept"}`, uninstall("budget", "{}", contentType, http.StatusOK))
	assert.DirExists(t, data)
	uninstall("budget", "{}", contentType, http.StatusNotFound)
	assert.JSONEq(t, `{"name":"budget","uninstalled":false,"data":"deleted"}`, uninstall("budget", `{"purge":true}`, contentType, http.StatusOK))
	assert.NoDirExists(t, data)
	uninstall("budget", `{"purge":true}`, contentType, http.StatusNotFound)

	install()
	assert.JSONEq(t, `{"name":"budget","uninstalled":true,"data":"deleted"}`, uninstall("budget", `{"purge":true}`, contentType, http.StatusOK))
	assert.NoDirExists(t, data)
	_, err = server.webPlugins.Install(webplugins.InstallRequest{
		Manifest: webplugins.Manifest{Name: "plain", APIVersion: 1}, Bundle: []byte("// OK"), Trust: true,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"plain","uninstalled":true}`, uninstall("plain", `{"purge":true}`, contentType, http.StatusOK))
}

func TestWebPluginUploadValidation(t *testing.T) {
	server := newWebPluginTestServer(t, &ServerConfig{AuthToken: "test-admin"})
	post := func(body, contentType string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", adminPluginAPI, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test-admin")
		r.Header.Set("Content-Type", contentType)
		servePluginRequest(t, server, r, status)
	}
	valid := pluginUpload("budget", "// OK")
	for _, bad := range []string{
		strings.Replace(valid, `"trust":true,`, "", 1),
		strings.Replace(valid, "true", "false", 1),
		strings.Replace(valid, `"trust":true`, `"trust":false,"trust":true`, 1),
		strings.Replace(valid, `"apiVersion":1`, `"apiVersion":2`, 1),
		strings.Replace(valid, `"apiVersion":1`, `"apiVersion":1,"entry":"other.js"`, 1),
		valid + "{}",
		pluginUpload("../path", "// bad"),
		pluginUpload("budget", ""),
		pluginUpload("budget", "\xff"),
	} {
		post(bad, "application/json", http.StatusBadRequest)
	}
	post(valid, "text/plain", http.StatusUnsupportedMediaType)
	post(strings.Repeat(" ", maxWebPluginRequestBytes+1), "application/json", http.StatusRequestEntityTooLarge)
	post(pluginUpload("budget", strings.Repeat("x", webplugins.MaxBundleBytes+1)), "application/json", http.StatusRequestEntityTooLarge)
	plugins, err := server.webPlugins.List()
	require.NoError(t, err)
	assert.Empty(t, plugins)
	post(pluginUpload("budget", strings.Repeat("x", webplugins.MaxBundleBytes)), "application/json; charset=utf-8", http.StatusOK)
}
