package main

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/plugins"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitHub makes gh clone a repository with the given files, and returns its commit.
func fakeGitHub(t *testing.T, files map[string]string) string {
	t.Helper()
	repo, bin := t.TempDir(), t.TempDir()
	for name, content := range files {
		path := filepath.Join(repo, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, string(output))
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "Add plugins")
	script := fmt.Sprintf(`#!/bin/sh
case "$1 $2" in
  "auth status") exit 0 ;;
  "repo clone") cp -R %q/. "$4" ;;
  *) exit 1 ;;
esac
`, repo)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return git("rev-parse", "HEAD")
}

// fakePluginServer keeps plugins in a real store behind the administrator API.
func fakePluginServer(t *testing.T) (*webplugins.Store, func(...string) (string, error)) {
	t.Helper()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	var store webplugins.Store
	run := webPluginCLI(t, "https://example.test", "admin-token", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/admin/web-plugins")
		var result any
		var err error
		if r.Method == http.MethodGet {
			var installed []webplugins.Installation
			installed, err = store.List()
			result = map[string]any{"plugins": installed}
		} else if name, uninstall := strings.CutSuffix(strings.TrimPrefix(path, "/"), "/uninstall"); uninstall {
			result, err = map[string]string{"name": name}, store.Uninstall(name)
		} else {
			var request webplugins.InstallRequest
			require.NoError(t, json.UnmarshalRead(r.Body, &request))
			result, err = store.Install(request)
		}
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			result = map[string]string{"error": err.Error()}
		}
		require.NoError(t, json.MarshalWrite(w, result))
	})
	return &store, run
}

// webPluginRepo has a skill, a built web plugin with a service, and one to build.
func webPluginRepo() map[string]string {
	return map[string]string{
		"skills/helper/SKILL.md":         "---\nname: helper\ndescription: Helper\n---\n",
		"web-plugins/budget/plugin.json": `{"name":"budget","apiVersion":1,"service":{"transport":"stdio","command":"node","args":["server.mjs"]}}`,
		"web-plugins/budget/index.js":    "// budget",
		"web-plugins/budget/server.mjs":  "// service",
		"web-plugins/forest/plugin.json": `{"name":"forest","apiVersion":1,"build":{"index":"main.jsx"}}`,
		"web-plugins/forest/main.jsx":    "// source",
		"web-plugins/shared/notes.txt":   "not a plugin",
	}
}

// fakeBun stands in for Bun and esbuild, exiting with this status. It creates the
// returned file when it runs.
func fakeBun(t *testing.T, status int) string {
	t.Helper()
	bin := t.TempDir()
	ran := filepath.Join(bin, "ran")
	script := fmt.Sprintf("#!/bin/sh\ntouch %q\necho '// built' > index.js\necho '{\"inputs\":{}}' > files.json\nexit %d\n", ran, status)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "bun"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return ran
}

func installedNames(t *testing.T, store *webplugins.Store) string {
	t.Helper()
	installed, err := store.List()
	require.NoError(t, err)
	names := []string{}
	for _, p := range installed {
		names = append(names, p.Name)
	}
	return strings.Join(names, " ")
}

func TestWebPluginInstallFromRepository(t *testing.T) {
	commit := fakeGitHub(t, webPluginRepo())
	store, run := fakePluginServer(t)
	built := fakeBun(t, 0)
	t.Chdir(t.TempDir())

	out, err := run("install", "owner/repo@v1")
	require.ErrorContains(t, err, "--trust")
	for _, detail := range []string{"budget (from owner/repo@" + commit[:7], "node server.mjs", "forest", "Built on this machine"} {
		assert.Contains(t, out, detail)
	}
	assert.NoFileExists(t, built, "nothing may be built before approval")
	assert.Empty(t, installedNames(t, store))

	cmd, _ := pluginCommand(t, "n")
	require.NoError(t, installWebPlugins(cmd, "owner/repo@v1"))
	assert.Empty(t, installedNames(t, store))
	cmd, _ = pluginCommand(t, "y")
	require.NoError(t, installWebPlugins(cmd, "owner/repo@v1"))
	assert.Equal(t, "budget forest", installedNames(t, store))
	installed, err := store.List()
	require.NoError(t, err)
	assert.Equal(t, &webplugins.Source{Repo: "owner/repo", Commit: commit}, installed[1].Source)
	bundle, err := store.Bundle("forest", installed[1].Digest)
	require.NoError(t, err)
	assert.Equal(t, "// built\n", string(bundle))
	out, err = run("list")
	require.NoError(t, err)
	assert.Contains(t, out, "owner/repo@"+commit[:7])

	_, err = run("install", "--trust", "someone/else")
	require.ErrorContains(t, err, "already installed from owner/repo")
	_, err = run("install", "--trust", "--force", "someone/else")
	require.NoError(t, err)
	_, err = run("install", "--trust", "./missing/folder")
	require.ErrorContains(t, err, "cannot open web plugin directory")
}

// pluginCommand makes a command with the flags of plugin add and remove. The answer
// is what someone types at a prompt; without one there is no terminal.
func pluginCommand(t *testing.T, answer string, args ...string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	original := isInteractive
	t.Cleanup(func() { isInteractive = original })
	isInteractive = func(io.Reader) bool { return answer != "" }
	cmd := &cobra.Command{}
	cmd.Flags().Bool("trust", false, "")
	cmd.Flags().Bool("force", false, "")
	addRemoteAdministrationFlags(cmd)
	require.NoError(t, cmd.ParseFlags(append(args, "--server", "https://example.test", "--auth-token", "admin-token")))
	cmd.SetContext(t.Context())
	cmd.SetIn(strings.NewReader(answer + "\n"))
	var out bytes.Buffer
	cmd.SetOut(&out)
	return cmd, &out
}

func pluginAdd(t *testing.T, answer string, args ...string) (string, error) {
	t.Helper()
	cmd, out := pluginCommand(t, answer, args...)
	force, _ := cmd.Flags().GetBool("force")
	installer, err := plugins.NewInstaller(plugins.WithForce(force))
	require.NoError(t, err)
	err = addPluginRepo(cmd, installer, "owner/repo@v1", false)
	return out.String(), err
}

func TestPluginAddAndRemoveWebPlugins(t *testing.T) {
	commit := fakeGitHub(t, webPluginRepo())
	store, _ := fakePluginServer(t)
	built := fakeBun(t, 0)
	t.Chdir(t.TempDir())
	const skill = ".kodelet/plugins/owner@repo/skills/helper/SKILL.md"
	remove := func(answer string) (string, error) {
		t.Helper()
		cmd, out := pluginCommand(t, answer)
		remover, err := plugins.NewRemover()
		require.NoError(t, err)
		err = removePlugin(cmd, remover, "owner/repo", false)
		return out.String(), err
	}

	for _, answer := range []string{"", "n"} {
		out, err := pluginAdd(t, answer, "--force")
		require.NoError(t, err)
		assert.Contains(t, out, "Skipped budget, forest.")
		assert.FileExists(t, skill)
		assert.NoFileExists(t, built)
		assert.Empty(t, installedNames(t, store))
	}
	out, err := pluginAdd(t, "y", "--force")
	require.NoError(t, err)
	assert.Equal(t, strings.ReplaceAll(`Fetching owner/repo@v1...

Web plugin: budget (from owner/repo@COMMIT)
  • Runs for everyone on https://example.test, with each user's access
  • Its service runs "node server.mjs" on the server as the Kodelet user

Web plugin: forest (from owner/repo@COMMIT)
  • Runs for everyone on https://example.test, with each user's access
  • Built on this machine first, which may download packages

Install budget, forest? [y/N]: Building forest...

✓ Installed owner/repo on this machine (.kodelet/plugins)
  Skills:      helper

✓ Installed budget on https://example.test
  Reload the Web UI to use it.
  Its service runs "node server.mjs" on the server as the Kodelet user
✓ Installed forest on https://example.test
  Reload the Web UI to use it.
`, "COMMIT", commit[:7]), out)
	assert.Equal(t, "budget forest", installedNames(t, store))
	_, err = pluginAdd(t, "y")
	require.ErrorContains(t, err, "--force")

	_, err = store.SetEnabled("forest", false)
	require.NoError(t, err)
	_, err = pluginAdd(t, "", "--force", "--trust")
	require.NoError(t, err)
	installed, err := store.List()
	require.NoError(t, err)
	assert.False(t, installed[1].Enabled, "an update must not re-enable a plugin")

	for _, answer := range []string{"", "n"} {
		out, err := remove(answer)
		require.NoError(t, err)
		assert.NoFileExists(t, skill)
		assert.Contains(t, out, "Kept budget, forest.")
		assert.Equal(t, "budget forest", installedNames(t, store))
	}
	out, err = remove("y")
	require.NoError(t, err)
	assert.Contains(t, out, "--purge budget")
	assert.NotContains(t, out, "--purge forest", "it has no service to save data")
	assert.Empty(t, installedNames(t, store))
	_, err = remove("y")
	require.ErrorIs(t, err, plugins.ErrNotInstalled)
}

func TestPluginAddInstallsNothingOnFailure(t *testing.T) {
	for name, test := range map[string]struct {
		remove string
		status int
		args   []string
		want   string
	}{
		"failed build":   {status: 1, args: []string{"--trust"}, want: "could not build forest"},
		"invalid plugin": {remove: "web-plugins/budget/index.js", args: []string{"--trust"}, want: `invalid web plugin in "web-plugins/budget"`},
		"all skipped":    {remove: "skills/helper/SKILL.md", want: "nothing was installed"},
	} {
		t.Run(name, func(t *testing.T) {
			files := webPluginRepo()
			delete(files, test.remove)
			fakeGitHub(t, files)
			store, _ := fakePluginServer(t)
			fakeBun(t, test.status)
			t.Chdir(t.TempDir())
			_, err := pluginAdd(t, "", test.args...)
			require.ErrorContains(t, err, test.want)
			assert.NoDirExists(t, ".kodelet")
			assert.Empty(t, installedNames(t, store))
		})
	}
}
