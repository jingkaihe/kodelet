package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A new reference or example must also be embedded.
func TestKodeletSkillHasEverythingItLinksTo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	installKodeletSkill(t.Context())
	dir := filepath.Join(home, ".kodelet", "skills", "kodelet")
	guide, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	require.NoError(t, err)
	links := regexp.MustCompile(`\]\(([^):#]+)`).FindAllStringSubmatch(string(guide), -1)
	require.NotEmpty(t, links)
	for _, link := range links {
		_, err := os.Stat(filepath.Join(dir, link[1]))
		assert.NoError(t, err)
	}
	assert.NoDirExists(t, filepath.Join(dir, "examples", "extensions", "workspace", "node_modules"))
}

func TestKodeletSkillNeverStopsARunner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".kodelet"), []byte("not a folder"), 0o600))
	assert.NotPanics(t, func() { installKodeletSkill(t.Context()) })
}
