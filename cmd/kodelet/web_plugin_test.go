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
		cmd.SetIn(strings.NewReader(""))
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
		case "POST " + api + "/budget/enable":
			fmt.Fprint(w, plugin)
		case "POST " + api + "/budget/disable":
			fmt.Fprint(w, strings.Replace(plugin, "true", "false", 1))
		case "POST " + api + "/budget/uninstall":
			data, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			requests = append(requests, string(data))
			fmt.Fprint(w, `{"name":"budget"}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"insufficient permissions"}`)
		}
	})
	for _, args := range [][]string{{"install", dir}, {"install", "--trust=false", dir}} {
		out, err := run(args...)
		require.ErrorContains(t, err, "--trust")
		assert.Contains(t, out, "budget")
	}
	_, err = run("disable", "../budget")
	require.ErrorContains(t, err, "name")
	_, err = run("install", "--trust", t.TempDir())
	require.ErrorContains(t, err, "plugin.json")
	assert.Empty(t, requests)

	out, err := run("install", "--trust", dir)
	require.NoError(t, err)
	assert.Contains(t, out, "✓ Installed budget on https://example.test/base\n")
	out, err = run("list")
	require.NoError(t, err)
	assert.Contains(t, out, digest)
	assert.Contains(t, out, "budget")
	assert.Contains(t, out, "enabled")
	assert.Contains(t, out, "other")
	assert.Contains(t, out, "disabled")
	out, err = run("disable", "budget")
	require.NoError(t, err)
	assert.Contains(t, out, "Disabled budget")
	out, err = run("enable", "budget")
	require.NoError(t, err)
	assert.Contains(t, out, "Enabled budget")
	out, err = run("uninstall", "budget")
	require.NoError(t, err)
	assert.Contains(t, out, "--purge budget")
	out, err = run("uninstall", "--purge", "budget")
	require.NoError(t, err)
	assert.Contains(t, out, "deleted")
	_, err = run("disable", "denied")
	require.ErrorContains(t, err, "insufficient permissions")
	assert.Equal(t, []string{
		"POST " + api, "GET " + api, "POST " + api + "/budget/disable", "POST " + api + "/budget/enable",
		"POST " + api + "/budget/uninstall", `{"purge":false}`,
		"POST " + api + "/budget/uninstall", `{"purge":true}`,
		"POST " + api + "/denied/disable",
	}, requests)
}

func TestWebPluginRunnerRPCReview(t *testing.T) {
	dir := t.TempDir()
	const manifest = `{"name":"files","apiVersion":1,"runnerRpc":{"extension":"org@repo/files","version":1,"methods":["files.list"]}}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.js"), []byte("// UI"), 0o600))
	var calls int
	run := webPluginCLI(t, "https://example.test", "admin", func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, fmt.Sprintf(`{"trust":true,"trustRunnerRpc":true,"manifest":%s,"bundle":"Ly8gVUk="}`, manifest), string(body))
		fmt.Fprint(w, manifest)
	})
	out, err := run("install", dir)
	require.ErrorContains(t, err, "--trust")
	assert.Zero(t, calls)
	assert.Contains(t, out, "Runner RPC: org@repo/files v1 (files.list)")
	out, err = run("install", "--trust", dir)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	assert.Contains(t, out, "Runner RPC: org@repo/files v1 (files.list)")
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
		plugin := fmt.Sprintf(`{"name":"budget","apiVersion":1,"service":{"transport":"stdio","command":"private-command"},"enabled":false,"digest":%q}`, strings.Repeat("a", 64))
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
	for _, warning := range []string{"Approval also covers any service", "serve.web_plugin_services.enabled: true", "admin bearer token", "authenticated web mode"} {
		assert.Contains(t, help, warning)
	}
	assert.NotContains(t, help, "--trust-service")
	out, err := run("install", "--trust-service", dir)
	require.ErrorContains(t, err, "--trust")
	assert.Contains(t, out, "node server.mjs")
	assert.Empty(t, requests)
	out, err = run("install", "--trust", dir)
	require.NoError(t, err)
	assert.Contains(t, out, "still disabled")
	assert.Contains(t, out, "private-command")
	out, err = run("list")
	require.NoError(t, err)
	assert.Contains(t, out, "stdio")
	assert.NotContains(t, out, "private-command")
	assert.Equal(t, []string{http.MethodPost, http.MethodGet}, requests)
}
