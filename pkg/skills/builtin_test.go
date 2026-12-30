package skills

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func builtinSkill(guide string) fstest.MapFS {
	return fstest.MapFS{
		"SKILL.md":            {Data: []byte("---\nname: helper\ndescription: Help\n---\n" + guide)},
		"references/guide.md": {Data: []byte(guide)},
		"examples/run":        {Data: []byte("#!/bin/sh\n")},
	}
}

func TestInstallBuiltinKeepsItsOwnCopyCurrent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".kodelet", "skills")
	dir := filepath.Join(root, "helper")
	guide := filepath.Join(dir, "references", "guide.md")

	first := builtinSkill("first")
	first["references/dropped.md"] = &fstest.MapFile{Data: []byte("old")}
	require.NoError(t, InstallBuiltin(first, "helper"))
	assert.FileExists(t, filepath.Join(dir, "references", "dropped.md"))
	info, err := os.Stat(filepath.Join(dir, "examples", "run"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())

	// The same version leaves the files alone.
	require.NoError(t, os.WriteFile(guide, []byte("a note"), 0o600))
	require.NoError(t, InstallBuiltin(first, "helper"))
	data, err := os.ReadFile(guide)
	require.NoError(t, err)
	assert.Equal(t, "a note", string(data))

	require.NoError(t, InstallBuiltin(builtinSkill("second"), "helper"))
	data, err = os.ReadFile(guide)
	require.NoError(t, err)
	assert.Equal(t, "second", string(data))
	assert.NoFileExists(t, filepath.Join(dir, "references", "dropped.md"))
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "nothing is left behind")

	discovery, err := NewDiscovery(WithDefaultDirsForCWD(t.TempDir()))
	require.NoError(t, err)
	skill, err := discovery.GetSkill("helper")
	require.NoError(t, err)
	assert.Equal(t, dir, skill.Directory)
	assert.Contains(t, skill.Content, "second")
}

func TestInstallBuiltinLeavesTheUsersSkillAlone(t *testing.T) {
	for _, kind := range []string{"folder", "link", "link to a managed copy"} {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			root := filepath.Join(home, ".kodelet", "skills")
			dir := filepath.Join(root, "helper")
			own := dir
			require.NoError(t, os.MkdirAll(root, 0o700))
			if kind != "folder" {
				own = t.TempDir()
				require.NoError(t, os.Symlink(own, dir))
			}
			if kind == "link to a managed copy" {
				require.NoError(t, os.WriteFile(filepath.Join(own, builtinMarker), []byte("another version"), 0o600))
			}
			require.NoError(t, os.MkdirAll(own, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(own, "SKILL.md"), []byte("mine"), 0o600))

			require.NoError(t, InstallBuiltin(builtinSkill("ours"), "helper"))
			data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
			require.NoError(t, err)
			assert.Equal(t, "mine", string(data))
			assert.NoFileExists(t, filepath.Join(own, "references", "guide.md"))
		})
	}
}

func TestInstallBuiltinReportsAFolderItCannotWrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".kodelet"), []byte("not a folder"), 0o600))
	require.Error(t, InstallBuiltin(builtinSkill("ours"), "helper"))
}
