package webplugins

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testUpload(name, source string) InstallRequest {
	return InstallRequest{
		Trust:    true,
		Manifest: Manifest{Name: name, APIVersion: 1},
		Bundle:   []byte(source),
	}
}

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", base)
	return &Store{}, filepath.Join(base, "web-plugins")
}

func TestWebPluginStoreFiles(t *testing.T) {
	store, dir := newTestStore(t)
	request := testUpload("budget", "// original")
	installed, err := store.Install(request)
	require.NoError(t, err)
	for _, path := range []string{dir, filepath.Join(dir, registryFile), filepath.Join(dir, installed.filename())} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Zero(t, info.Mode().Perm()&0o077)
	}
	// Fail a replacement after validation. Unregistered files must not be
	// discovered, and the last committed version must still work on restart.
	next := testUpload("budget", "// replacement")
	blocked := filepath.Join(dir, "budget."+digest(next.Bundle)+".js")
	require.NoError(t, os.Mkdir(blocked, 0o700))
	_, err = store.Install(next)
	require.Error(t, err)
	require.NoError(t, os.Remove(blocked))
	require.NoError(t, os.WriteFile(blocked, next.Bundle, 0o600))
	var restarted Store
	list, err := restarted.List()
	require.NoError(t, err)
	assert.Equal(t, []Installation{installed}, list)
	_, err = restarted.Bundle("budget", digest(next.Bundle))
	assert.ErrorIs(t, err, ErrNotFound)
	data, err := restarted.Bundle(installed.Name, installed.Digest)
	require.NoError(t, err)
	assert.Equal(t, request.Bundle, data)
	_, err = restarted.Install(next)
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(dir, installed.filename()))
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, files, 2)
	_, err = restarted.SetEnabled("budget", false)
	require.NoError(t, err)
	_, err = store.Bundle("budget", digest(next.Bundle))
	assert.ErrorIs(t, err, ErrNotFound)

	updated, err := store.Install(request)
	require.NoError(t, err)
	assert.False(t, updated.Enabled, "an update must not re-enable a plugin")
	updated, err = store.SetEnabled("budget", true)
	require.NoError(t, err)
	assert.Equal(t, installed, updated)
	_, err = store.Bundle("budget", installed.Digest)
	require.NoError(t, err)
	_, err = store.SetEnabled("unknown", true)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestRunnerCallFollowsApprovedInstallation(t *testing.T) {
	store, dir := newTestStore(t)
	request := testUpload("files", "// files")
	request.Manifest.RunnerRPC = &RunnerRPC{
		Extension: "org@repo/files", Version: 1, Methods: []string{"files.list"},
	}
	request.Approve()
	p, err := store.Install(request)
	require.NoError(t, err)
	assert.NotEqual(t, digest(request.Bundle), p.Digest)

	begin := func() context.Context {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		manifest, release, err := store.BeginRunnerCall(p.Name, p.Digest, "files.list", cancel)
		require.NoError(t, err)
		t.Cleanup(release)
		assert.Equal(t, p.Manifest, manifest)
		return ctx
	}
	deny := func(version, method string) {
		t.Helper()
		_, _, err := store.BeginRunnerCall(p.Name, version, method, func() {})
		assert.ErrorIs(t, err, ErrNotFound)
	}

	deny(p.Digest, "files.read")
	ctx := begin()
	old := p.Digest
	request.Manifest.RunnerRPC.Methods = append(request.Manifest.RunnerRPC.Methods, "files.read")
	p, err = store.Install(request)
	require.NoError(t, err)
	assert.NotEqual(t, old, p.Digest)
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
	deny(old, "files.list")

	ctx = begin()
	_, err = store.SetEnabled(p.Name, false)
	require.NoError(t, err)
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
	deny(p.Digest, "files.list")
	_, err = store.SetEnabled(p.Name, true)
	require.NoError(t, err)
	ctx = begin()
	require.NoError(t, os.WriteFile(filepath.Join(dir, p.filename()), []byte("// changed"), 0o600))
	_, _, err = store.BeginRunnerCall(p.Name, p.Digest, "files.list", func() {})
	assert.ErrorContains(t, err, "digest mismatch")
	require.NoError(t, store.Uninstall(p.Name))
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestWebPluginSource(t *testing.T) {
	store, _ := newTestStore(t)
	install := func(repo, commit string, force bool) (Installation, error) {
		request := testUpload("budget", "// "+commit)
		request.Force = force
		if repo != "" {
			request.Source = &Source{Repo: repo, Commit: commit}
		}
		return store.Install(request)
	}
	first, second := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var invalid InvalidError
	for _, bad := range [][2]string{{"../a/b", first}, {"owner/repo", "main"}} {
		_, err := install(bad[0], bad[1], false)
		assert.ErrorAs(t, err, &invalid, "%q", bad)
	}

	installed, err := install("owner/repo", first, false)
	require.NoError(t, err)
	assert.Equal(t, "owner/repo@aaaaaaa", installed.Source.String())
	_, err = install("Owner/Repo", second, false) // GitHub ignores case
	require.NoError(t, err)
	for _, other := range []string{"someone/repo", ""} {
		_, err = install(other, first, false)
		require.ErrorAs(t, err, &invalid)
		assert.Contains(t, err.Error(), "installed from Owner/Repo@bbbbbbb")
	}
	list, err := (&Store{}).List()
	require.NoError(t, err)
	assert.Equal(t, second, list[0].Source.Commit)

	replaced, err := install("", first, true)
	require.NoError(t, err)
	assert.Nil(t, replaced.Source)
	_, err = install("owner/repo", first, false)
	assert.ErrorContains(t, err, "installed from a folder")
}

func TestWebPluginStoreRejectsSymlinksAndModifiedBytes(t *testing.T) {
	store, dir := newTestStore(t)
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, dir))
	request := testUpload("budget", "// plugin")
	_, err := store.Install(request)
	require.Error(t, err)
	files, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, files)
	require.NoError(t, os.Remove(dir))
	p, err := store.Install(request)
	require.NoError(t, err)
	bundle := filepath.Join(dir, p.filename())
	require.NoError(t, os.WriteFile(bundle, []byte("// changed"), 0o600))
	data, err := store.Bundle(p.Name, p.Digest)
	assert.Error(t, err)
	assert.Empty(t, data)
	require.NoError(t, os.WriteFile(bundle, request.Bundle, 0o600))
	for _, path := range []string{bundle, filepath.Join(dir, registryFile)} {
		target := filepath.Join(outside, filepath.Base(path))
		require.NoError(t, os.Rename(path, target))
		require.NoError(t, os.Symlink(target, path))
		data, err := store.Bundle(p.Name, p.Digest)
		assert.Error(t, err)
		assert.Empty(t, data)
		require.NoError(t, os.Rename(target, path))
	}
	registryPath := filepath.Join(dir, registryFile)
	data, err = os.ReadFile(registryPath)
	require.NoError(t, err)
	for _, bad := range []string{
		"null",
		strings.Replace(string(data), p.Name, "../outside", 1),
		strings.Replace(string(data), p.Digest, "../outside", 1),
	} {
		require.NoError(t, os.WriteFile(registryPath, []byte(bad), 0o600))
		_, err = store.List()
		assert.Error(t, err)
		_, err = store.Install(request)
		assert.Error(t, err)
	}
}

func TestWebPluginConcurrentInstalls(t *testing.T) {
	store, _ := newTestStore(t)
	var wg sync.WaitGroup
	const count = 12
	for i := range count {
		wg.Go(func() {
			name := fmt.Sprintf("plugin-%02d", i)
			p, err := store.Install(testUpload(name, "// "+name))
			if assert.NoError(t, err) {
				data, err := store.Bundle(p.Name, p.Digest)
				assert.NoError(t, err)
				assert.Equal(t, "// "+name, string(data))
			}
		})
	}
	wg.Wait()
	list, err := store.List()
	require.NoError(t, err)
	require.Len(t, list, count)
	for i, p := range list {
		assert.Equal(t, fmt.Sprintf("plugin-%02d", i), p.Name)
	}
}

func registryServiceUpload() InstallRequest {
	r := testUpload("budget", "// UI")
	r.TrustService = true
	r.Manifest.Service = &ServiceConfig{
		Transport: "stdio",
		Command:   "node",
		Args:      []string{"--no-warnings", "server.mjs"},
	}
	r.Server = []byte("// service")
	return r
}

func TestWebPluginServiceInstallValidation(t *testing.T) {
	store, dir := newTestStore(t)
	for name, change := range map[string]func(*InstallRequest){
		"no UI trust":       func(r *InstallRequest) { r.Trust = false },
		"no service trust":  func(r *InstallRequest) { r.TrustService = false },
		"missing script":    func(r *InstallRequest) { r.Server = nil },
		"empty script":      func(r *InstallRequest) { r.Server = []byte{} },
		"bad UTF-8":         func(r *InstallRequest) { r.Server = []byte{0xff} },
		"no service":        func(r *InstallRequest) { r.Manifest.Service = nil },
		"unrequested file":  func(r *InstallRequest) { r.Manifest.Service.Args = []string{"./server.mjs"} },
		"http with script":  func(r *InstallRequest) { r.Manifest.Service = &ServiceConfig{Transport: "http"} },
		"oversize manifest": func(r *InstallRequest) { r.Manifest.Service.Command = strings.Repeat("a", maxManifestBytes) },
		"http without approval": func(r *InstallRequest) {
			r.Manifest.Service = &ServiceConfig{Transport: "http"}
			r.Server, r.TrustService = nil, false
		},
	} {
		r := registryServiceUpload()
		change(&r)
		_, err := store.Install(r)
		var invalid InvalidError
		assert.ErrorAs(t, err, &invalid, name)
	}
	r := registryServiceUpload()
	r.Server = bytes.Repeat([]byte{'x'}, MaxServerBytes+1)
	_, err := store.Install(r)
	require.ErrorIs(t, err, ErrServerTooLarge)
	assert.NoDirExists(t, dir)
	r.Server = r.Server[:MaxServerBytes]
	_, err = store.Install(r)
	require.NoError(t, err)
}

func TestWebPluginServiceLifecycle(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("KODELET_BASE_PATH", "relative-base")
	root, err := filepath.Abs("relative-base/web-plugins")
	require.NoError(t, err)
	var store Store
	r := registryServiceUpload()
	body, err := json.Marshal(r)
	require.NoError(t, err)
	var decoded InstallRequest
	require.NoError(t, json.UnmarshalRead(bytes.NewReader(body), &decoded, json.RejectUnknownMembers(true)))
	require.Equal(t, r, decoded)
	p, err := store.Install(decoded)
	require.NoError(t, err)
	assert.NotEqual(t, digest(r.Bundle), p.Digest)
	assert.NoDirExists(t, filepath.Join(root, "data"))
	var restarted Store
	config, script, dir, err := restarted.ResolveService(p.Name, p.Digest)
	require.NoError(t, err)
	assert.Equal(t, *r.Manifest.Service, config)
	assert.Equal(t, filepath.Join(root, p.serverFilename()), script)
	assert.Equal(t, filepath.Join(root, "data", "budget"), dir)
	for _, path := range []string{dir, filepath.Dir(dir), script} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Zero(t, info.Mode().Perm()&0o077)
	}
	contents, err := os.ReadFile(script)
	require.NoError(t, err)
	assert.Equal(t, r.Server, contents)
	state := filepath.Join(dir, "state")
	require.NoError(t, os.WriteFile(state, []byte("kept"), 0o600))
	bundle, err := restarted.Bundle(p.Name, p.Digest)
	require.NoError(t, err)
	assert.Equal(t, r.Bundle, bundle)

	_, err = restarted.SetEnabled(p.Name, false)
	require.NoError(t, err)
	_, _, _, err = store.ResolveService(p.Name, p.Digest)
	require.ErrorIs(t, err, ErrNotFound)
	reenabled, err := store.SetEnabled(p.Name, true)
	require.NoError(t, err)
	assert.Equal(t, p, reenabled)

	// Change each independently: the previous version must become inaccessible
	// and its files must disappear, but the state directory stays put.
	for _, update := range []func(){
		func() { r.Server = []byte("// server update") },
		func() { r.Bundle = []byte("// UI update") },
		func() { r.Manifest.Service.Args[0] = "--trace-warnings" },
		func() {
			r.Server = nil
			r.Manifest.Service = &ServiceConfig{Transport: "stdio", Command: "preinstalled", Args: []string{"a b", "$PWD"}}
		},
		func() { r.Manifest.Service = &ServiceConfig{Transport: "http"} },
	} {
		update()
		next, err := store.Install(r)
		require.NoError(t, err)
		assert.NotEqual(t, p.Digest, next.Digest)
		assert.NoFileExists(t, filepath.Join(root, p.filename()))
		assert.NoFileExists(t, filepath.Join(root, p.serverFilename()))
		_, _, _, err = restarted.ResolveService(p.Name, p.Digest)
		require.ErrorIs(t, err, ErrNotFound)
		config, path, currentDir, err := restarted.ResolveService(next.Name, next.Digest)
		require.NoError(t, err)
		assert.Equal(t, *r.Manifest.Service, config)
		assert.Equal(t, dir, currentDir)
		assert.Equal(t, r.Server == nil, path == "")
		p = next
	}
	ui, err := store.Install(testUpload(p.Name, string(r.Bundle)))
	require.NoError(t, err)
	assert.Equal(t, digest(r.Bundle), ui.Digest)
	_, _, _, err = store.ResolveService(ui.Name, ui.Digest)
	require.ErrorIs(t, err, ErrNotFound)
	contents, err = os.ReadFile(state)
	require.NoError(t, err)
	assert.Equal(t, "kept", string(contents))
}

func TestWebPluginUninstall(t *testing.T) {
	store, root := newTestStore(t)
	r := registryServiceUpload()
	p, err := store.Install(r)
	require.NoError(t, err)
	_, _, data, err := store.ResolveService(p.Name, p.Digest)
	require.NoError(t, err)
	state := filepath.Join(data, "state")
	require.NoError(t, os.WriteFile(state, []byte("kept"), 0o600))
	other, err := store.Install(testUpload("other", "// other"))
	require.NoError(t, err)

	require.NoError(t, store.Uninstall(p.Name))
	require.ErrorIs(t, store.Uninstall(p.Name), ErrNotFound)
	_, _, _, err = store.ResolveService(p.Name, p.Digest)
	require.ErrorIs(t, err, ErrNotFound)
	assert.NoFileExists(t, filepath.Join(root, p.filename()))
	assert.NoFileExists(t, filepath.Join(root, p.serverFilename()))
	list, err := store.List()
	require.NoError(t, err)
	assert.Equal(t, []Installation{other}, list)
	assert.FileExists(t, state)

	// Removing the last plugin must leave a registry that still loads.
	require.NoError(t, store.Uninstall(other.Name))
	_, err = store.Install(r)
	require.NoError(t, err)
	assert.FileExists(t, state, "a later install finds the data")
}

func TestWebPluginDeleteData(t *testing.T) {
	store, root := newTestStore(t)
	_, err := store.Install(testUpload("other", "// other"))
	require.NoError(t, err)
	require.ErrorIs(t, store.DeleteData("budget"), ErrNotFound)
	var invalid InvalidError
	require.ErrorAs(t, store.DeleteData("../budget"), &invalid)

	// Links inside the data go, but never what they point to.
	outside := t.TempDir()
	victim := filepath.Join(outside, "budget", "file")
	require.NoError(t, os.Mkdir(filepath.Dir(victim), 0o700))
	require.NoError(t, os.WriteFile(victim, nil, 0o600))
	data := filepath.Join(root, "data")
	require.NoError(t, os.MkdirAll(filepath.Join(data, "budget"), 0o700))
	require.NoError(t, os.Symlink(outside, filepath.Join(data, "budget", "link")))
	require.NoError(t, store.DeleteData("budget"))
	assert.NoDirExists(t, filepath.Join(data, "budget"))
	require.NoError(t, os.Remove(data))
	require.NoError(t, os.Symlink(outside, data))
	require.Error(t, store.DeleteData("budget"))
	assert.FileExists(t, victim)
}

func TestWebPluginServiceIntegrity(t *testing.T) {
	store, root := newTestStore(t)
	p, err := store.Install(registryServiceUpload())
	require.NoError(t, err)
	reject := func() {
		t.Helper()
		config, script, dir, err := store.ResolveService(p.Name, p.Digest)
		require.Error(t, err)
		assert.Empty(t, config)
		assert.Empty(t, script)
		assert.Empty(t, dir)
		bundle, err := store.Bundle(p.Name, p.Digest)
		require.Error(t, err)
		assert.Empty(t, bundle)
		assert.NoDirExists(t, filepath.Join(root, "data"))
	}
	for _, name := range []string{p.filename(), p.serverFilename(), registryFile} {
		path := filepath.Join(root, name)
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		changed := []byte("// changed")
		if name == registryFile {
			changed = bytes.Replace(original, []byte(`"node"`), []byte(`"other"`), 1)
		}
		require.NoError(t, os.WriteFile(path, changed, 0o600))
		reject()
		require.NoError(t, os.WriteFile(path, original, 0o600))
		require.NoError(t, os.Rename(path, path+".real"))
		reject()
		require.NoError(t, os.Symlink(path+".real", path))
		reject()
		require.NoError(t, os.Rename(path+".real", path))
	}
	outside := t.TempDir()
	for _, path := range []string{filepath.Join(root, "data"), filepath.Join(root, "data", p.Name)} {
		require.NoError(t, os.Symlink(outside, path))
		_, _, _, err := store.ResolveService(p.Name, p.Digest)
		require.Error(t, err)
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.Mkdir(path, 0o700))
		require.NoError(t, os.Chmod(path, 0o755))
		_, _, _, err = store.ResolveService(p.Name, p.Digest)
		require.ErrorContains(t, err, "private")
		require.NoError(t, os.Chmod(path, 0o700))
	}
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, entries)
	_, _, _, err = store.ResolveService(p.Name, p.Digest)
	require.NoError(t, err)
}

func TestWebPluginServiceRollback(t *testing.T) {
	store, root := newTestStore(t)
	r := registryServiceUpload()
	old, err := store.Install(r)
	require.NoError(t, err)
	r.Server = []byte("// new")
	version, err := r.Manifest.versionDigest(r.Bundle, r.Server)
	require.NoError(t, err)
	// Force failure publishing the second file. Only the old pair should remain.
	blocked := filepath.Join(root, old.Name+"."+version+".mjs")
	require.NoError(t, os.Mkdir(blocked, 0o700))
	_, err = store.Install(r)
	require.Error(t, err)
	require.NoError(t, os.Remove(blocked))
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Len(t, entries, 3)
	_, _, _, err = store.ResolveService(old.Name, version)
	require.ErrorIs(t, err, ErrNotFound)
	_, script, _, err := store.ResolveService(old.Name, old.Digest)
	require.NoError(t, err)
	data, err := os.ReadFile(script)
	require.NoError(t, err)
	assert.Equal(t, "// service", string(data))
}
