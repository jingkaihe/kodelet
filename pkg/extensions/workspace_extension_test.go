package extensions

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceExtensionResolvesOnlyApprovedGlobalInstallation(t *testing.T) {
	const id = "acme@repo/files"
	cwd := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", cwd)
	local := filepath.Join(cwd, ".kodelet", "plugins", "acme@repo", "extensions")
	writeExecutable(t, filepath.Join(local, "kodelet-extension-files"), "workspace")
	writeExecutable(t, filepath.Join(cwd, "kodelet-extension-files"), "path")
	writeExecutable(t, filepath.Join(home, ".kodelet", "extensions", "kodelet-extension-files"), "standalone")
	trusted := DefaultConfig()
	trusted.Config = map[string]map[string]any{id: {"origin": "runner"}}
	effective := DefaultConfig()
	effective.GlobalDir = local
	effective.Config = map[string]map[string]any{id: {"origin": "untrusted"}}
	resolve := func() (*WorkspaceExtension, error) {
		return ResolveWorkspaceExtension(id, cwd, trusted, effective)
	}
	_, err := resolve()
	require.ErrorIs(t, err, RPCUnavailable)
	global := filepath.Join(home, ".kodelet", "plugins", "acme@repo", "extensions")
	executable := writeExecutable(t, filepath.Join(global, "files", "kodelet-extension-files"), "global")
	trusted.Allow = []string{id}
	effective.Allow = []string{executable}
	first, err := resolve()
	require.NoError(t, err)
	assert.Equal(t, executable, first.extension.ExecPath)
	assert.Equal(t, "runner", first.config["origin"])
	effective.Config = nil
	second, err := resolve()
	require.NoError(t, err)
	assert.True(t, first.Matches(second))

	for _, config := range []*Config{&trusted, &effective} {
		before := *config
		config.Enabled = false
		_, err = resolve()
		require.ErrorIs(t, err, RPCForbidden)
		config.Enabled = true
		config.Allow = []string{"acme@repo/other"}
		_, err = resolve()
		require.ErrorIs(t, err, RPCForbidden)
		config.Allow = nil
		config.Deny = []string{filepath.Dir(executable)}
		_, err = resolve()
		require.ErrorIs(t, err, RPCForbidden)
		config.Deny = []string{"acme@repo/other"}
		changed, err := resolve()
		require.NoError(t, err)
		assert.False(t, first.Matches(changed))
		*config = before
	}
	require.NoError(t, os.Rename(executable, executable+".old"))
	writeExecutable(t, executable, "global")
	replaced, err := resolve()
	require.NoError(t, err)
	assert.False(t, first.Matches(replaced))
	writeExecutable(t, filepath.Join(global, "kodelet-extension-files"), "ambiguous")
	_, err = resolve()
	require.ErrorIs(t, err, RPCIncompatible)
}

func TestWorkspaceExtensionPolicyWithLinkedInstallation(t *testing.T) {
	home, base, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.Symlink(base, filepath.Join(home, ".kodelet")))
	pkg := filepath.Join("plugins", "acme@repo")
	entry := filepath.Join(pkg, "extensions", "files", "kodelet-extension-files")
	target := filepath.Join(pkg, "bin", "files")
	writeExecutable(t, filepath.Join(base, target), "global")
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(base, entry)), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(base, target), filepath.Join(base, entry)))

	const id = "acme@repo/files"
	trusted, workspace := DefaultConfig(), DefaultConfig()
	trusted.Allow = []string{filepath.Join("~", ".kodelet", entry)}
	workspace.Allow = []string{filepath.Join(base, filepath.Dir(entry))}
	snapshot, err := ResolveWorkspaceExtension(id, cwd, trusted, workspace)
	require.NoError(t, err)
	assert.Equal(t, normalizePath(filepath.Join(base, target), ""), snapshot.extension.ExecPath)

	for _, config := range []*Config{&trusted, &workspace} {
		for _, root := range []string{base, filepath.Join(home, ".kodelet"), "~/.kodelet"} {
			for _, path := range []string{entry, filepath.Dir(entry), target} {
				config.Deny = []string{filepath.Join(root, path)}
				_, err := ResolveWorkspaceExtension(id, cwd, trusted, workspace)
				require.ErrorIs(t, err, RPCForbidden, "deny %s", config.Deny)
			}
		}
		config.Deny = nil
	}
}

func TestWorkspaceExtensionRejectsRedirects(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	config := DefaultConfig()
	for _, id := range []string{"files", "session:files", "a@b/../files", "../a@b/files", "a@b/.", "a@b/files/*"} {
		_, err := ResolveWorkspaceExtension(id, cwd, config, config)
		require.ErrorIs(t, err, RPCForbidden)
	}
	plugins := filepath.Join(home, ".kodelet", "plugins")
	other := filepath.Join(cwd, "other")
	foreign := writeExecutable(t, filepath.Join(other, "extensions", "kodelet-extension-files"), "foreign")
	require.NoError(t, os.MkdirAll(plugins, 0o755))
	pkg := filepath.Join(plugins, "a@b")
	extensions := filepath.Join(pkg, "extensions")
	executable := filepath.Join(extensions, "kodelet-extension-files")
	for _, link := range []struct{ target, path string }{
		{other, pkg},
		{filepath.Join(other, "extensions"), extensions},
		{foreign, executable},
	} {
		require.NoError(t, os.Symlink(link.target, link.path))
		_, err := ResolveWorkspaceExtension("a@b/files", cwd, config, config)
		require.Error(t, err)
		require.NoError(t, os.Remove(link.path))
		if link.path != executable {
			require.NoError(t, os.Mkdir(link.path, 0o755))
		}
	}
	writeExecutable(t, executable, "global")
	snapshot, err := ResolveWorkspaceExtension("a@b/files", cwd, config, config)
	require.NoError(t, err)
	assert.Equal(t, normalizePath(executable, ""), snapshot.extension.ExecPath)
}
