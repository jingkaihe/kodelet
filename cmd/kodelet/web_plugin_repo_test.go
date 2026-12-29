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

const (
	budgetManifest = `{"name":"budget","apiVersion":1,"service":{"transport":"stdio","command":"node","args":["server.mjs"]}}`
	forestManifest = `{"name":"forest","apiVersion":1}`
)

func webPluginRepo() map[string]string {
	return map[string]string{
		"web-plugins/budget/plugin.json": budgetManifest,
		"web-plugins/budget/index.js":    "// budget",
		"web-plugins/budget/server.mjs":  "// service",
		"web-plugins/forest/plugin.json": forestManifest,
		"web-plugins/forest/index.js":    "// forest",
		"web-plugins/shared/notes.txt":   "not a plugin",
	}
}

// addSourcePlugin makes forest in webPluginRepo a plugin that has to be built, by
// a stand-in for Bun that exits with the given status. It returns Bun's log.
func addSourcePlugin(t *testing.T, files map[string]string, status int) string {
	t.Helper()
	files["web-plugins/forest/plugin.json"] = `{"name":"forest","apiVersion":1,"build":{"index":"main.jsx"}}`
	files["web-plugins/forest/main.jsx"] = "// source"
	delete(files, "web-plugins/forest/index.js")
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	script := fmt.Sprintf(`#!/bin/sh
echo "bun $*" >> %q
for arg; do
  case "$arg" in
    --outfile=*) echo "// built forest" > "${arg#--outfile=}" ;;
    --metafile=*) echo '{"inputs":{},"outputs":{}}' > "${arg#--metafile=}" ;;
  esac
done
exit %d
`, log, status)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "bun"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func installedNames(t *testing.T, store *webplugins.Store) []string {
	t.Helper()
	installed, err := store.List()
	require.NoError(t, err)
	names := []string{}
	for _, p := range installed {
		names = append(names, p.Name)
	}
	return names
}

func TestWebPluginInstallFromRepository(t *testing.T) {
	commit := fakeGitHub(t, webPluginRepo())
	store, run := fakePluginServer(t)
	t.Chdir(t.TempDir())

	out, err := run("install", "owner/repo@v1")
	require.ErrorContains(t, err, "--trust")
	for _, detail := range []string{"owner/repo at commit " + commit, "budget", "node server.mjs", "forest"} {
		assert.Contains(t, out, detail)
	}
	assert.Empty(t, installedNames(t, store))

	_, err = run("install", "--trust", "owner/repo@v1")
	require.NoError(t, err)
	installed, err := store.List()
	require.NoError(t, err)
	require.Len(t, installed, 2)
	for _, p := range installed {
		assert.True(t, p.Enabled)
		assert.Equal(t, &webplugins.Source{Repo: "owner/repo", Commit: commit}, p.Source)
	}
	out, err = run("list")
	require.NoError(t, err)
	assert.Contains(t, out, "owner/repo@"+commit[:7])

	_, err = run("install", "--trust", "someone/else")
	require.ErrorContains(t, err, "already installed from owner/repo")
	_, err = run("install", "--trust", "--force", "someone/else")
	require.NoError(t, err)

	// A folder wins over a repository of the same name.
	require.NoError(t, os.MkdirAll("owner/repo", 0o755))
	require.NoError(t, os.WriteFile("owner/repo/plugin.json", []byte(`{"name":"local","apiVersion":1}`), 0o644))
	require.NoError(t, os.WriteFile("owner/repo/index.js", []byte("// local"), 0o644))
	_, err = run("install", "--trust", "owner/repo")
	require.NoError(t, err)
	assert.Contains(t, installedNames(t, store), "local")
	_, err = run("install", "--trust", "./missing/folder")
	require.ErrorContains(t, err, "cannot open web plugin directory")
}

func TestWebPluginRepositoryIsCheckedFirst(t *testing.T) {
	for name, test := range map[string]struct {
		change func(map[string]string)
		want   string
	}{
		"invalid plugin": {func(files map[string]string) { delete(files, "web-plugins/forest/index.js") }, `web-plugins/"forest"`},
		"same name":      {func(files map[string]string) { files["web-plugins/budget/plugin.json"] = forestManifest }, "more than one web plugin named forest"},
		"no plugins":     {func(files map[string]string) { clear(files); files["README.md"] = "Hello" }, "no web plugins found in owner/repo"},
	} {
		t.Run(name, func(t *testing.T) {
			files := webPluginRepo()
			test.change(files)
			fakeGitHub(t, files)
			store, run := fakePluginServer(t)
			_, err := run("install", "--trust", "owner/repo")
			require.ErrorContains(t, err, test.want)
			assert.Empty(t, installedNames(t, store))
		})
	}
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

func TestPluginAddAndRemoveWebPlugins(t *testing.T) {
	files := webPluginRepo()
	files["skills/helper/SKILL.md"] = "---\nname: helper\ndescription: Helper\n---\n"
	fakeGitHub(t, files)
	store, _ := fakePluginServer(t)
	t.Chdir(t.TempDir())
	const skill = ".kodelet/plugins/owner@repo/skills/helper/SKILL.md"
	add := func(answer string, args ...string) (string, error) {
		t.Helper()
		cmd, out := pluginCommand(t, answer, args...)
		force, _ := cmd.Flags().GetBool("force")
		installer, err := plugins.NewInstaller(plugins.WithForce(force))
		require.NoError(t, err)
		err = addPluginRepo(cmd, installer, "owner/repo@v1", false)
		return out.String(), err
	}
	remove := func(answer string) (string, error) {
		t.Helper()
		cmd, out := pluginCommand(t, answer)
		remover, err := plugins.NewRemover()
		require.NoError(t, err)
		err = removePlugin(cmd, remover, "owner/repo")
		return out.String(), err
	}

	out, err := add("")
	require.NoError(t, err)
	assert.FileExists(t, skill)
	assert.Contains(t, out, "kodelet web-plugin install --trust owner/repo@v1 --server https://example.test")
	out, err = add("n", "--force")
	require.NoError(t, err)
	assert.Contains(t, out, "node server.mjs")
	assert.Contains(t, out, "everyone on https://example.test")
	assert.Empty(t, installedNames(t, store))
	_, err = add("y", "--force")
	require.NoError(t, err)
	assert.Equal(t, []string{"budget", "forest"}, installedNames(t, store))

	_, err = store.SetEnabled("forest", false)
	require.NoError(t, err)
	_, err = add("", "--force", "--trust")
	require.NoError(t, err)
	installed, err := store.List()
	require.NoError(t, err)
	assert.False(t, installed[1].Enabled)

	out, err = remove("")
	require.NoError(t, err)
	assert.NoFileExists(t, skill)
	assert.Contains(t, out, "kodelet web-plugin uninstall")
	_, err = remove("n")
	require.NoError(t, err)
	assert.Len(t, installedNames(t, store), 2)
	_, err = remove("y")
	require.NoError(t, err)
	assert.Empty(t, installedNames(t, store))
	_, err = remove("y")
	require.ErrorIs(t, err, plugins.ErrNotInstalled)
}

func TestPluginAddRepositoryWithOnlyWebPlugins(t *testing.T) {
	fakeGitHub(t, webPluginRepo())
	store, _ := fakePluginServer(t)
	t.Chdir(t.TempDir())
	installer, err := plugins.NewInstaller()
	require.NoError(t, err)

	cmd, _ := pluginCommand(t, "")
	require.ErrorContains(t, addPluginRepo(cmd, installer, "owner/repo", false), "nothing installed")
	cmd, _ = pluginCommand(t, "", "--trust")
	require.NoError(t, addPluginRepo(cmd, installer, "owner/repo", false))
	assert.Len(t, installedNames(t, store), 2)
	assert.NoDirExists(t, ".kodelet")
}

func TestWebPluginInstallBuildsAfterApproval(t *testing.T) {
	files := webPluginRepo()
	log := addSourcePlugin(t, files, 0)
	fakeGitHub(t, files)
	store, run := fakePluginServer(t)
	t.Chdir(t.TempDir())

	out, err := run("install", "owner/repo")
	require.ErrorContains(t, err, "--trust")
	assert.Contains(t, out, "main.jsx")
	assert.NoFileExists(t, log, "nothing may be built before approval")

	_, err = run("install", "--trust", "owner/repo")
	require.NoError(t, err)
	assert.Equal(t, []string{"budget", "forest"}, installedNames(t, store))
	installed, err := store.List()
	require.NoError(t, err)
	bundle, err := store.Bundle("forest", installed[1].Digest)
	require.NoError(t, err)
	assert.Equal(t, "// built forest\n", string(bundle))

	require.NoError(t, os.WriteFile("plugin.json", []byte(`{"name":"local","apiVersion":1,"build":{"index":"main.jsx"}}`), 0o644))
	require.NoError(t, os.WriteFile("main.jsx", []byte("// source"), 0o644))
	_, err = run("install", "--trust", ".")
	require.NoError(t, err)
	assert.Contains(t, installedNames(t, store), "local")
}

func TestPluginAddBuildsAfterApproval(t *testing.T) {
	for name, test := range map[string]struct {
		answer    string
		args      []string
		status    int
		wantErr   string
		wantBuild bool
		wantSkill bool
		want      []string
	}{
		"no terminal":  {wantSkill: true, want: []string{}},
		"no":           {answer: "n", wantSkill: true, want: []string{}},
		"yes":          {answer: "y", wantBuild: true, wantSkill: true, want: []string{"budget", "forest"}},
		"trusted":      {args: []string{"--trust"}, wantBuild: true, wantSkill: true, want: []string{"budget", "forest"}},
		"failed build": {args: []string{"--trust"}, status: 1, wantErr: "could not build forest", wantBuild: true, want: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			files := webPluginRepo()
			files["skills/helper/SKILL.md"] = "---\nname: helper\ndescription: Helper\n---\n"
			log := addSourcePlugin(t, files, test.status)
			fakeGitHub(t, files)
			store, _ := fakePluginServer(t)
			t.Chdir(t.TempDir())
			installer, err := plugins.NewInstaller()
			require.NoError(t, err)

			cmd, out := pluginCommand(t, test.answer, test.args...)
			err = addPluginRepo(cmd, installer, "owner/repo", false)
			if test.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, test.wantErr)
			}
			if len(test.args) == 0 {
				assert.Contains(t, out.String(), "main.jsx")
			}
			_, err = os.Stat(log)
			assert.Equal(t, test.wantBuild, err == nil)
			_, err = os.Stat(".kodelet/plugins/owner@repo/skills/helper/SKILL.md")
			assert.Equal(t, test.wantSkill, err == nil)
			assert.Equal(t, test.want, installedNames(t, store))
		})
	}
}

func TestPluginAddChecksForAnInstalledCopyFirst(t *testing.T) {
	files := webPluginRepo()
	files["skills/helper/SKILL.md"] = "---\nname: helper\ndescription: Helper\n---\n"
	log := addSourcePlugin(t, files, 0)
	fakeGitHub(t, files)
	fakePluginServer(t)
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(".kodelet/plugins/owner@repo", 0o755))
	installer, err := plugins.NewInstaller()
	require.NoError(t, err)
	cmd, _ := pluginCommand(t, "", "--trust")
	require.ErrorContains(t, addPluginRepo(cmd, installer, "owner/repo", false), "--force")
	assert.NoFileExists(t, log)
}

func TestWebPluginInstallWarnsAboutSourceCode(t *testing.T) {
	files := map[string]string{
		"web-plugins/forest/plugin.json": forestManifest,
		"web-plugins/forest/index.js":    "import css from './forest.css';",
	}
	fakeGitHub(t, files)
	store, _ := fakePluginServer(t)
	t.Chdir(t.TempDir())
	installer, err := plugins.NewInstaller()
	require.NoError(t, err)
	cmd, out := pluginCommand(t, "", "--trust")
	require.NoError(t, addPluginRepo(cmd, installer, "owner/repo", false))
	assert.Contains(t, out.String(), "forest: index.js imports other files")
	assert.Equal(t, []string{"forest"}, installedNames(t, store))
}
