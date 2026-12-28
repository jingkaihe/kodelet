package webplugins

import (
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
	_, err := ReadDirectory("does-not-exist", false)
	require.ErrorContains(t, err, "--trust")
	_, err = ReadDirectory("", true)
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
		_, err := ReadDirectory(dir, true)
		assert.Error(t, err)
	}
	require.NoError(t, os.WriteFile(manifest, []byte(valid), 0o600))
	request, err := ReadDirectory(dir, true)
	require.NoError(t, err)
	assert.True(t, request.Trust)
	assert.Equal(t, "budget", request.Manifest.Name)
	assert.Equal(t, "// bundle", string(request.Bundle))

	link := filepath.Join(t.TempDir(), "linked")
	require.NoError(t, os.Symlink(dir, link))
	_, err = ReadDirectory(link+"/", true)
	assert.Error(t, err)
	for _, file := range []string{manifest, bundle} {
		require.NoError(t, os.Rename(file, file+".real"))
		require.NoError(t, os.Symlink(filepath.Base(file)+".real", file))
		_, err := ReadDirectory(dir, true)
		assert.Error(t, err)
		require.NoError(t, os.Rename(file+".real", file))
	}
	require.NoError(t, os.WriteFile(bundle, make([]byte, MaxBundleBytes+1), 0o600))
	_, err = ReadDirectory(dir, true)
	assert.ErrorContains(t, err, "exceeds")
	require.NoError(t, os.Remove(bundle))
	require.NoError(t, unix.Mkfifo(bundle, 0o600))
	_, err = ReadDirectory(dir, true)
	assert.ErrorContains(t, err, "regular file")
}
