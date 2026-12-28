package webplugins

import (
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

func TestWebPluginStoreFiles(t *testing.T) {
	base := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", base)
	dir := filepath.Join(base, "web-plugins")
	var store Store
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
	_, err = restarted.Disable("budget")
	require.NoError(t, err)
	_, err = store.Bundle("budget", digest(next.Bundle))
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestWebPluginStoreRejectsSymlinksAndModifiedBytes(t *testing.T) {
	base := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", base)
	dir := filepath.Join(base, "web-plugins")
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, dir))
	var store Store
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
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	var store Store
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
