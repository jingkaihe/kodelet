package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPluginCommands(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	install := func(base, repo, name string) {
		t.Helper()
		dir := filepath.Join(base, ".kodelet", "plugins", repo, "commands")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(`#!/bin/sh
echo invoked >> "$HOME/calls"
test -x "$KODELET_EXECUTABLE" && test -n "$KODELET_CLI_VERSION" || exit 99
printf '<%s>\n' "$@"
exit 23
`), 0o755))
	}
	install(home, "owner@tools", "deploy")
	install(home, "owner@tools", "kodelet-command-build-app")
	install(home, "owner@tools", "web-plugin")
	install(home, "owner@tools", "panel")
	install(workspace, "local", "local-only")
	install(workspace, "local", "deploy")
	run := func(code int, args ...string) string {
		t.Helper()
		env := []string{"HOME=" + home, "KODELET_TEST_CLI_PROCESS=1", "KODELET_EXECUTABLE=stale"}
		cmd := daemonCLIProcess(t.Context(), t, workspace, env, args...)
		out, err := cmd.CombinedOutput()
		if code == 0 {
			require.NoError(t, err, "%s", out)
		} else {
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, "%s", out)
			require.Equal(t, code, exit.ExitCode(), "%s", out)
		}
		return string(out)
	}
	help := run(0, "--help")
	assert.Contains(t, help, "deploy")
	assert.Contains(t, help, "build-app")
	assert.NotContains(t, help, "local-only")
	assert.Contains(t, run(0, "web-plugin", "--help"), "Install or update")
	assert.Contains(t, run(0, "panel", "--help"), "kodelet panel check")
	assert.Contains(t, run(0, "__complete", "dep"), "deploy")
	assert.NoFileExists(t, filepath.Join(home, "calls"))
	assert.Equal(t, "<push>\n<--model>\n<one two>\n<-->\n<--flag>\n", run(23, "deploy", "push", "--model", "one two", "--", "--flag"))
	assert.Equal(t, "<--help>\n", run(23, "build-app", "--help"))
	install(home, "other", "deploy")
	assert.Contains(t, run(1, "deploy"), "multiple plugins provide")
	calls, err := os.ReadFile(filepath.Join(home, "calls"))
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(calls), "invoked"))
}
