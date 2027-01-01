package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTrialPlugin(t *testing.T, manifest, bundle string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.js"), []byte(bundle), 0o600))
	return dir
}

func runWebPlugin(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runUI(t, append([]string{"web-plugin"}, args...)...)
}

func runUI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newUICommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestWebPluginHostVersion(t *testing.T) {
	t.Setenv("KODELET_CLI_VERSION", "other-release")
	_, err := runWebPlugin(t, "source")
	require.ErrorContains(t, err, "matching kodelet other-release")
}

func TestWebPluginSourceMatchesTheGuide(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	out, err := runWebPlugin(t, "source")
	require.NoError(t, err)
	dir := strings.TrimSpace(out)
	guideDir := filepath.Join(dir, "docs/web-plugins")
	guide, err := os.ReadFile(filepath.Join(guideDir, "README.md"))
	require.NoError(t, err)
	localLinks := regexp.MustCompile(`\]\(([^):#]+)[#)]`)
	for _, link := range localLinks.FindAllStringSubmatch(string(guide), -1) {
		assert.FileExists(t, filepath.Join(guideDir, link[1]))
	}
	const ui = "pkg/webui/frontend/src/"
	for _, path := range []string{
		"docs/web-plugins/jeeves/avatars/bob.webp",
		"docs/web-plugins/files/extensions/files/files.mjs",
		"docs/web-plugins/files/extensions/files/package-lock.json",
		"docs/web-plugins/files/web-plugins/files/plugin.json",
		"docs/web-plugins/files/web-plugins/files/index.tsx",
		"docs/web-plugins/files/web-plugins/files/client.ts",
		"docs/web-plugins/files/web-plugins/files/files.module.css",
		"sdk/typescript/src/workspace-rpc.ts",
		"sdk/typescript/src/web/client.ts",
		"sdk/typescript/src/web/transport.ts",
		"sdk/typescript/src/web/types.ts",
		"sdk/typescript/src/service.ts",
		"sdk/typescript/src/service/sqlite.ts",
		ui + "components/chat/ChatComposer.tsx",
		ui + "components/chat/ChatTranscript.tsx",
		ui + "components/chat/ChatToolActivity.tsx",
		ui + "components/chat/ChatSidebar.tsx",
		ui + "components/chat/ConversationTabs.tsx",
		ui + "components/tool-renderers",
		ui + "styles/composer.css",
		ui + "styles/chat.css",
		ui + "styles/content.css",
		ui + "styles/sidebar.css",
		ui + "styles/tool-activity.css",
		ui + "styles/foundation.css",
	} {
		_, err := os.Stat(filepath.Join(dir, path))
		assert.NoError(t, err)
	}
	assert.NoDirExists(t, filepath.Join(dir, "docs/web-plugins/jeeves/dist"))
	launcher, err := os.Stat(filepath.Join(guideDir, "files/extensions/files/kodelet-extension-files"))
	require.NoError(t, err)
	assert.NotZero(t, launcher.Mode().Perm()&0o100)
	assert.NoFileExists(t, filepath.Join(dir, ui+"plugins/WebPlugins.test.tsx"))
}

func TestWebPluginCheckRejectsWhatItCannotTry(t *testing.T) {
	dir := writeTrialPlugin(t, `{"name":"notes","apiVersion":1,"service":{"transport":"http"}}`, "export default () => {}")
	_, err := runWebPlugin(t, "check", dir)
	require.ErrorContains(t, err, "HTTP service")
	dir = writeTrialPlugin(t, `{"name":"notes","apiVersion":1}`, "export default () => {}")
	_, err = runWebPlugin(t, "check", dir, "--width", "10")
	require.ErrorContains(t, err, "--width")
	_, err = runWebPlugin(t, "check", dir, "--script", filepath.Join(dir, "missing.js"))
	require.ErrorContains(t, err, "missing.js")
	_, err = runWebPlugin(t, "check", dir, "--extension", dir)
	require.ErrorContains(t, err, "runnerRpc")
}

func TestTrialRunnerCopiesOnlyAnExplicitCompanionAndPlainData(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	const id = "example@package/notes"
	const name = "kodelet-extension-notes"
	require.ErrorContains(t, copyTrialExtension(home, id, dir), "one executable")
	launcher := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(launcher, []byte("sample"), 0o600))
	require.ErrorContains(t, copyTrialExtension(home, id, dir), "regular executable")
	require.NoError(t, os.Chmod(launcher, 0o700))
	require.NoError(t, copyTrialExtension(home, id, dir))
	copied := filepath.Join(home, ".kodelet/plugins/example@package/extensions/notes", name)
	stat, err := os.Lstat(copied)
	require.NoError(t, err)
	assert.True(t, stat.Mode().IsRegular())
	assert.NotZero(t, stat.Mode().Perm()&0o100)
	require.NoError(t, os.Remove(launcher))
	assert.FileExists(t, copied)
	require.NoError(t, os.Symlink(copied, launcher))
	require.ErrorContains(t, copyTrialExtension(home, id, dir), "regular executable")

	workspace := t.TempDir()
	require.NoError(t, prepareTrialWorkspace(workspace, ""))
	assert.FileExists(t, filepath.Join(workspace, "src/main.ts"))
	require.ErrorContains(t, prepareTrialWorkspace(t.TempDir(), dir), "link")
	require.NoError(t, os.Remove(launcher))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.txt"), []byte("from fixture"), 0o600))
	other := t.TempDir()
	require.NoError(t, prepareTrialWorkspace(other, dir))
	assert.FileExists(t, filepath.Join(other, "one.txt"))
	assert.NoFileExists(t, filepath.Join(other, "src/main.ts"))
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".kodelet"), 0o700))
	require.ErrorContains(t, prepareTrialWorkspace(t.TempDir(), dir), "plain test data")
}

// This is the guide's example, in a real browser and against a real server.
func TestWebPluginCheckInChrome(t *testing.T) {
	chrome := os.Getenv("KODELET_BROWSER_TEST_EXECUTABLE")
	if chrome == "" {
		t.Skip("set KODELET_BROWSER_TEST_EXECUTABLE to explicitly opt into an isolated real-browser test")
	}
	bin := t.TempDir()
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../kodelet", ".")
	output, err := build.CombinedOutput()
	require.NoError(t, err, "%s", output)
	checkFailure := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), filepath.Join(bin, "kodelet"), append([]string{"web-plugin", "check"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.Error(t, err)
		require.Contains(t, string(out), "draft-meter has errors")
		return string(out)
	}
	t.Setenv("KODELET_BROWSER_EXECUTABLE", chrome)
	t.Setenv("KODELET_SERVER", "http://127.0.0.1:1") // The user's own server stays out of it.

	const manifest = `{"name":"draft-meter","apiVersion":1}`
	guide, err := os.ReadFile("../../docs/web-plugins/README.md")
	require.NoError(t, err)
	_, example, _ := strings.Cut(string(guide), "```js\n")
	example, _, _ = strings.Cut(example, "```")
	_, script, _ := strings.Cut(string(guide), "<<'EOF'\n")
	script, _, _ = strings.Cut(script, "EOF\n")
	scripts := t.TempDir()
	save := filepath.Join(scripts, "meter.js")
	require.NoError(t, os.WriteFile(save, []byte(script+"\n"), 0o600))
	stop := filepath.Join(scripts, "stop.js")
	require.NoError(t, os.WriteFile(stop, []byte("await click('Nothing')"), 0o600))
	shots := filepath.Join(scripts, "shots")

	out := checkFailure(writeTrialPlugin(t, manifest, example),
		"--out", shots, "--script", save, "--script", stop)
	assert.Contains(t, out, "Added slots: composer.footer; themes: none")
	assert.Contains(t, out, `{"focused":true}`)
	assert.Contains(t, out, "No control is named Nothing")
	assert.Contains(t, out, "(line 1)")
	assert.NotContains(t, out, "Layout problems")
	assert.NotContains(t, out, "Other errors")
	for _, name := range []string{"new-chat", "chat", "phone", "dark", "script-1", "script-2"} {
		assert.FileExists(t, filepath.Join(shots, name+".png"))
	}

	broken := writeTrialPlugin(t, manifest, "export default ({ replace }) => replace('sidebar', ({ data }) => data.chats.length)")
	out = checkFailure(broken, "--out", shots)
	assert.Contains(t, out, "Cannot read properties of undefined")
	assert.Contains(t, out, "index.js:1:")

	broken = writeTrialPlugin(t, manifest, "export default ({ replace }) => {\n  replace('sidebar', () => null;\n}")
	out = checkFailure(broken, "--out", shots)
	assert.Contains(t, out, "at index.js:2:28: replace('sidebar', () => null;")
	assert.NotContains(t, out, "Other errors", "the page logs the same failure")

	broken = writeTrialPlugin(t, manifest, `
export default function activate({ React, replace }) {
  replace('composer.footer', function Footer({ BuiltIn }) {
    const [broken, setBroken] = React.useState(false);
    if (broken) throw new Error('Crash after click');
    return React.createElement(React.Fragment, null, React.createElement(BuiltIn),
      React.createElement('button', { type: 'button', onClick: () => setBroken(true) }, 'Try me'));
  });
}`)
	first := filepath.Join(scripts, "click.js")
	second := filepath.Join(scripts, "reload.js")
	require.NoError(t, os.WriteFile(first, []byte(`await click('Try me');`), 0o600))
	require.NoError(t, os.WriteFile(second, []byte(`return controls('Try me').length;`), 0o600))
	out = checkFailure(broken, "--out", shots, "--script", first, "--script", second)
	assert.Contains(t, out, "Failed:\n  Error: Crash after click")
	assert.Contains(t, out, "reload.js returned:\n  1")

	// Exercise the exported pair, not a mock RPC client or an installed extension.
	source := t.TempDir()
	require.NoError(t, writeWebPluginSource(source))
	files := filepath.Join(source, "docs/web-plugins/files")
	fixture := t.TempDir()
	require.NoError(t, prepareTrialWorkspace(fixture, ""))
	require.NoError(t, os.WriteFile(filepath.Join(fixture, "trial.txt"), []byte("found on the runner"), 0o600))
	_, example, ok := strings.Cut(string(guide), "### Try both parts together")
	require.True(t, ok)
	_, example, ok = strings.Cut(example, "<<'EOF'\n")
	require.True(t, ok)
	example, _, ok = strings.Cut(example, "EOF\n")
	require.True(t, ok)
	browse := filepath.Join(scripts, "browse.js")
	require.NoError(t, os.WriteFile(browse, []byte(example), 0o600))
	preview := filepath.Join(scripts, "preview.js")
	require.NoError(t, os.WriteFile(preview, []byte(`
const panel = await openPanel('files');
await click('trial.txt');
await until(() => panel.innerText.includes('found on the runner'));
await type('Inspect ');
await click('Insert path');
return document.querySelector('.composer-editor').value;
`), 0o600))
	check := exec.CommandContext(t.Context(), filepath.Join(bin, "kodelet"),
		"web-plugin", "check", filepath.Join(files, "web-plugins/files"),
		"--extension", filepath.Join(files, "extensions/files"),
		"--fixture", fixture, "--script", browse, "--script", preview, "--out", shots)
	output, err = check.CombinedOutput()
	require.NoError(t, err, "%s", output)
	assert.Contains(t, string(output), "panels: files")
	assert.Contains(t, string(output), "browse.js returned:\n  \"src/main.ts\"")
	assert.Contains(t, string(output), "Inspect trial.txt")
	assert.NotContains(t, string(output), "Other errors")
	for _, name := range []string{"panel-files", "phone-panel-files"} {
		assert.FileExists(t, filepath.Join(shots, name+".png"))
	}
}
