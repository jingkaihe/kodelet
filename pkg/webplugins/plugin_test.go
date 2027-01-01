package webplugins

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestWebPluginName(t *testing.T) {
	for _, name := range []string{"a", "a-b-1", "budget", "a" + strings.Repeat("0", 63)} {
		assert.NoError(t, ValidateName(name))
	}
	for _, name := range []string{"", " Budget", "ABC", "a_b", "1a", "-a", "é", "a.b", "a/b", "../x", "a\n", strings.Repeat("a", 65)} {
		assert.Error(t, ValidateName(name), "%q", name)
	}
}

func TestWebPluginReadDirectory(t *testing.T) {
	const valid = `{"name":"budget","apiVersion":1}`
	dir := t.TempDir()
	manifest := filepath.Join(dir, "plugin.json")
	bundle := filepath.Join(dir, "index.js")
	_, err := ReadDirectory("")
	require.ErrorContains(t, err, "directory is required")
	require.NoError(t, os.WriteFile(bundle, []byte("// bundle"), 0o600))
	for _, bad := range []string{
		valid + "{}",
		valid + strings.Repeat(" ", maxManifestBytes),
		`{"name":"first","name":"second","apiVersion":1}`,
		`{"name":"budget","apiVersion":1,"entry":"../index.js"}`,
		`{"name":"budget","apiVersion":2}`,
		`{"name":"budget"}`,
		`{"name":"../bad","apiVersion":1}`,
	} {
		require.NoError(t, os.WriteFile(manifest, []byte(bad), 0o600))
		_, err := ReadDirectory(dir)
		assert.Error(t, err)
	}
	require.NoError(t, os.WriteFile(manifest, []byte(valid), 0o600))
	request, err := ReadDirectory(dir)
	require.NoError(t, err)
	assert.Error(t, request.validate(), "reading a plugin must not approve it")
	request.Approve()
	assert.NoError(t, request.validate())
	assert.False(t, request.TrustService)
	assert.Equal(t, "budget", request.Manifest.Name)
	assert.Equal(t, "// bundle", string(request.Bundle))

	link := filepath.Join(t.TempDir(), "linked")
	require.NoError(t, os.Symlink(dir, link))
	_, err = ReadDirectory(link + "/")
	assert.Error(t, err)
	for _, file := range []string{manifest, bundle} {
		require.NoError(t, os.Rename(file, file+".real"))
		require.NoError(t, os.Symlink(filepath.Base(file)+".real", file))
		_, err := ReadDirectory(dir)
		assert.Error(t, err)
		require.NoError(t, os.Rename(file+".real", file))
	}
	require.NoError(t, os.WriteFile(bundle, make([]byte, MaxBundleBytes+1), 0o600))
	_, err = ReadDirectory(dir)
	assert.ErrorContains(t, err, "exceeds")
	require.NoError(t, os.Remove(bundle))
	require.NoError(t, unix.Mkfifo(bundle, 0o600))
	_, err = ReadDirectory(dir)
	assert.ErrorContains(t, err, "regular file")
}

func TestRunnerRPCManifest(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.js"), []byte("// UI"), 0o600))
	const binding = `{"extension":"owner@repo/files","version":1,"methods":["files.list","files.read"]}`
	read := func(value string) (*Package, error) {
		t.Helper()
		manifest := fmt.Sprintf(`{"name":"files","apiVersion":1,"runnerRpc":%s}`, value)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600))
		return ReadDirectory(dir)
	}
	for _, bad := range []string{
		"null", "{}", strings.ReplaceAll(binding, "owner@repo/files", "files"),
		strings.ReplaceAll(binding, "owner@repo/files", "../bin/files"),
		strings.ReplaceAll(binding, "owner@repo/files", "owner@repo/../files"),
		strings.ReplaceAll(binding, ":1", ":0"),
		strings.ReplaceAll(binding, `["files.list","files.read"]`, "[]"),
		strings.ReplaceAll(binding, "files.list", "files.read"),
		strings.ReplaceAll(binding, "files.list", "rpc.call"),
		strings.ReplaceAll(binding, "files.list", "*"),
		strings.ReplaceAll(binding, "files.list", "bad name"),
		strings.ReplaceAll(binding, "files.list", strings.Repeat("a", 129)),
		strings.ReplaceAll(binding, "}", `,"command":"run"}`),
	} {
		_, err := read(bad)
		assert.Error(t, err, bad)
	}
	p, err := read(binding)
	require.NoError(t, err)
	p.Trust = true
	require.ErrorContains(t, p.validate(), "trustRunnerRpc")
	p.Approve()
	require.NoError(t, p.validate())
	assert.False(t, p.TrustService)
	assert.Equal(t, "Runner RPC: owner@repo/files v1 (files.list, files.read)", p.Manifest.RunnerRPCSummary())
	p.Manifest.Service = &ServiceConfig{Transport: "http"}
	assert.Contains(t, p.Manifest.RunnerRPCSummary(), "service can receive runner data")
}

func TestWebPluginServiceManifest(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.js"), []byte("// UI"), 0o600))
	for _, service := range []string{
		`null`,
		`{}`,
		`{"transport":"tcp"}`,
		`{"transport":"stdio","transport":"http"}`,
		`{"transport":"http","url":"https://example.test"}`,
		`{"transport":"http","token":"secret"}`,
		`{"transport":"http","command":"node"}`,
		`{"transport":"http","command":""}`,
		`{"transport":"http","args":[]}`,
		`{"transport":"stdio"}`,
		`{"transport":"stdio","command":"  "}`,
		`{"transport":"stdio","command":"a\u0000b"}`,
		`{"transport":"stdio","command":"node","args":["\u0000"]}`,
		`{"transport":"stdio","command":"node","args":[null]}`,
		`{"transport":"stdio","command":"node","args":null}`,
		`{"transport":"stdio","command":"node","args":"server.mjs"}`,
		`{"transport":"stdio","command":"node","env":{}}`,
	} {
		manifest := fmt.Sprintf(`{"name":"budget","apiVersion":1,"service":%s}`, service)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600))
		_, err := ReadDirectory(dir)
		assert.Error(t, err, "local: %s", service)

		body := fmt.Sprintf(`{"manifest":%s,"bundle":"eA==","trust":true,"trustService":true}`, manifest)
		var request InstallRequest
		err = json.Unmarshal([]byte(body), &request, json.RejectUnknownMembers(true))
		if err == nil {
			err = request.validate()
		}
		assert.Error(t, err, "wire: %s", service)
	}
}

func TestWebPluginReadServiceDirectory(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "plugin.json")
	script := filepath.Join(dir, "server.mjs")
	writeManifest := func(service string) {
		t.Helper()
		data := fmt.Sprintf(`{"name":"budget","apiVersion":1,"service":%s}`, service)
		require.NoError(t, os.WriteFile(manifest, []byte(data), 0o600))
	}
	writeManifest(`{"transport":"stdio","command":"node","args":["--no-warnings","server.mjs"]}`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.js"), []byte("// UI"), 0o600))
	_, err := ReadDirectory(dir)
	require.ErrorContains(t, err, "server.mjs")
	for _, bad := range [][]byte{nil, {0xff}, make([]byte, MaxServerBytes+1)} {
		require.NoError(t, os.WriteFile(script, bad, 0o600))
		_, err = ReadDirectory(dir)
		assert.ErrorContains(t, err, "server.mjs")
	}
	content := []byte("// service £\r\n")
	require.NoError(t, os.WriteFile(script, content, 0o600))
	upload, err := ReadDirectory(dir)
	require.NoError(t, err)
	upload.Approve()
	assert.NoError(t, upload.validate())
	assert.Equal(t, content, upload.Server)
	assert.Equal(t, `runs "node --no-warnings server.mjs" on the server as the Kodelet user`, upload.Manifest.ServiceSummary())
	require.NoError(t, os.Rename(script, script+".real"))
	require.NoError(t, os.Symlink(script+".real", script))
	_, err = ReadDirectory(dir)
	assert.ErrorContains(t, err, "server.mjs")

	// Never open the script for a daemon-provided command or HTTP endpoint.
	for service, summary := range map[string]string{
		`{"transport":"stdio","command":"helper","args":["--file=server.mjs","$HOME","a b\u001b[2K"]}`: `"helper --file=server.mjs $HOME a b\x1b[2K"`,
		`{"transport":"http"}`: "HTTP service configured on the server",
	} {
		writeManifest(service)
		upload, err := ReadDirectory(dir)
		require.NoError(t, err)
		assert.Nil(t, upload.Server)
		assert.Contains(t, upload.Manifest.ServiceSummary(), summary)
	}
}
