package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func webPluginCLI(t *testing.T, server, token string, handle http.HandlerFunc) func(...string) (string, error) {
	t.Helper()
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = controlPlaneAuthRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "example.test", r.URL.Host)
		assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
		if r.Body != nil {
			defer r.Body.Close()
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		}
		w := httptest.NewRecorder()
		handle(w, r)
		return w.Result(), nil
	})
	return func(args ...string) (string, error) {
		cmd := newWebPluginCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append(args, "--server", server, "--auth-token", token))
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}
}

func TestWebPluginCommand(t *testing.T) {
	command, _, err := rootCmd.Find([]string{"web-plugin", "install"})
	require.NoError(t, err)
	require.Equal(t, "install", command.Name())
	assert.Contains(t, command.Long, "unsandboxed")
	assert.Contains(t, command.Long, "signed-in privileges")
	assert.Nil(t, command.Flag("runner"))
	dir := t.TempDir()
	const source = "// prebuilt\r\nexport default '£';\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"budget","apiVersion":1}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.js"), []byte(source), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ignored.txt"), []byte("not uploaded"), 0o600))

	const api = "/base/api/admin/web-plugins"
	digest := strings.Repeat("a", 64)
	plugin := fmt.Sprintf(`{"name":"budget","apiVersion":1,"enabled":true,"digest":%q}`, digest)
	var requests []string
	run := webPluginCLI(t, "https://example.test/base", "test-token", func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		requests = append(requests, key)
		switch key {
		case "POST " + api:
			data, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, fmt.Sprintf(`{"manifest":{"name":"budget","apiVersion":1},"trust":true,"bundle":%q}`,
				base64.StdEncoding.EncodeToString([]byte(source))), string(data))
			fmt.Fprint(w, plugin)
		case "GET " + api:
			fmt.Fprintf(w, `{"plugins":[%s,{"name":"other","apiVersion":1,"enabled":false,"digest":%q}]}`, plugin, digest)
		case "POST " + api + "/budget/disable":
			fmt.Fprint(w, strings.Replace(plugin, "true", "false", 1))
		default:
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"insufficient permissions"}`)
		}
	})
	for _, args := range [][]string{{"install", dir}, {"install", "--trust=false", dir}} {
		_, err = run(args...)
		require.ErrorContains(t, err, "--trust")
	}
	_, err = run("disable", "../budget")
	require.ErrorContains(t, err, "name")
	_, err = run("install", "--trust", t.TempDir())
	require.ErrorContains(t, err, "plugin.json")
	assert.Empty(t, requests)

	out, err := run("install", "--trust", dir)
	require.NoError(t, err)
	assert.Contains(t, out, "enabled budget")
	assert.Contains(t, out, digest)
	out, err = run("list")
	require.NoError(t, err)
	assert.Contains(t, out, "budget")
	assert.Contains(t, out, "enabled")
	assert.Contains(t, out, "other")
	assert.Contains(t, out, "disabled")
	out, err = run("disable", "budget")
	require.NoError(t, err)
	assert.Contains(t, out, "Disabled budget")
	_, err = run("disable", "denied")
	require.ErrorContains(t, err, "insufficient permissions")
	assert.Equal(t, []string{
		"POST " + api, "GET " + api, "POST " + api + "/budget/disable", "POST " + api + "/denied/disable",
	}, requests)
}

func TestWebPluginUninstallCommand(t *testing.T) {
	var body string
	reply, status := "", http.StatusOK
	run := webPluginCLI(t, "https://example.test", "test-token", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST /api/admin/web-plugins/budget/uninstall", r.Method+" "+r.URL.Path)
		data, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		body = string(data)
		w.WriteHeader(status)
		fmt.Fprint(w, reply)
	})
	_, err := run("uninstall", "../budget")
	require.ErrorContains(t, err, "name")
	_, err = run("uninstall")
	require.Error(t, err)
	assert.Empty(t, body)

	reply = `{"name":"budget","uninstalled":true,"data":"kept"}`
	out, err := run("uninstall", "budget")
	require.NoError(t, err)
	assert.JSONEq(t, "{}", body)
	assert.Contains(t, out, "Uninstalled budget. Reload")
	assert.Contains(t, out, "--purge")
	reply = `{"name":"budget","uninstalled":true}`
	out, err = run("uninstall", "budget")
	require.NoError(t, err)
	assert.NotContains(t, out, "data")
	reply = `{"name":"budget","uninstalled":true,"data":"deleted"}`
	out, err = run("uninstall", "--purge", "budget")
	require.NoError(t, err)
	assert.JSONEq(t, `{"purge":true}`, body)
	assert.Contains(t, out, "Uninstalled budget and deleted its service data.")
	reply = `{"name":"budget","uninstalled":false,"data":"deleted"}`
	out, err = run("uninstall", "--purge", "budget")
	require.NoError(t, err)
	assert.Contains(t, out, "kept from an earlier install")
	assert.NotContains(t, out, "Uninstalled")
	reply, status = `{"error":"web plugin not found"}`, http.StatusNotFound
	_, err = run("uninstall", "budget")
	require.ErrorContains(t, err, "web plugin not found")
}

func TestWebPluginCommandService(t *testing.T) {
	dir := t.TempDir()
	const manifest = `{"name":"budget","apiVersion":1,"service":{"transport":"stdio","command":"node","args":["server.mjs"]}}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.js"), []byte("// UI"), 0o600))
	const script = "// reviewed service £\r\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "server.mjs"), []byte(script), 0o600))
	var requests []string
	run := webPluginCLI(t, "https://example.test", "admin-token", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/admin/web-plugins", r.URL.Path)
		requests = append(requests, r.Method)
		plugin := fmt.Sprintf(`{"name":"budget","apiVersion":1,"service":{"transport":"stdio","command":"private-command"},"enabled":true,"digest":%q}`, strings.Repeat("a", 64))
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, fmt.Sprintf(`{"manifest":%s,"trust":true,"trustService":true,"bundle":%q,"server":%q}`,
				manifest, base64.StdEncoding.EncodeToString([]byte("// UI")), base64.StdEncoding.EncodeToString([]byte(script))), string(body))
			fmt.Fprint(w, plugin)
		} else {
			fmt.Fprintf(w, `{"plugins":[%s]}`, plugin)
		}
	})
	help, err := run("install", "--help")
	require.NoError(t, err)
	for _, warning := range []string{"--trust-service", "serve.web_plugin_services.enabled: true", "admin bearer token", "authenticated web mode"} {
		assert.Contains(t, help, warning)
	}
	_, err = run("install", "--trust-service", dir)
	require.ErrorContains(t, err, "--trust:")
	_, err = run("install", "--trust", "--trust-service=false", dir)
	require.ErrorContains(t, err, "--trust-service")
	assert.Empty(t, requests)
	_, err = run("install", "--trust", "--trust-service", dir)
	require.NoError(t, err)
	out, err := run("list")
	require.NoError(t, err)
	assert.Contains(t, out, "stdio")
	assert.NotContains(t, out, "private-command")
	assert.Equal(t, []string{http.MethodPost, http.MethodGet}, requests)
}
