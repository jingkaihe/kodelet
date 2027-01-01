package main

import (
	"bytes"
	"encoding/json"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUICompanion(t *testing.T) {
	t.Setenv("KODELET_EXECUTABLE", "/bin/kodelet")
	for _, group := range []string{"panel", "web-plugin"} {
		out, err := runUI(t, group, "check", "--help")
		require.NoError(t, err)
		assert.Contains(t, out, "kodelet "+group+" check")
		assert.NotContains(t, out, "kodelet-command-ui")
	}
	t.Setenv("KODELET_CLI_VERSION", "other-release")
	_, err := runUI(t, "panel", "source")
	require.ErrorContains(t, err, "kodelet-command-ui")
}

func panelSource(t *testing.T) string {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	out, err := runUI(t, "panel", "source")
	require.NoError(t, err)
	dir := strings.TrimSpace(out)
	for _, name := range []string{
		"README.md", "reviews/panel.html", "approve.js", "data.json",
		"pkg/tools/panel_guide.md", "pkg/panels/base.css", "pkg/panels/bridge.js", "pkg/panels/template.go",
	} {
		assert.FileExists(t, filepath.Join(dir, name))
	}
	info, err := os.Stat(filepath.Join(dir, "reviews/kodelet-extension-reviews"))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode().Perm()&0o100)
	return dir
}

func TestPanelCheckInputs(t *testing.T) {
	dir := panelSource(t)
	page := filepath.Join(dir, "reviews/panel.html")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "either an HTML file"},
		{[]string{page, "--extension", dir}, "either an HTML file"},
		{[]string{page, "--template", "reviews"}, "requires --extension"},
		{[]string{page, "--width", "199"}, "between 200 and 2000"},
		{[]string{page, "--site", "http://no.example"}, "site"},
		{[]string{page, "--fixture", page}, "invalid fixture"},
		{[]string{dir}, "HTML file"},
		{[]string{"--extension", page}, "regular executable"},
		{[]string{"--extension", dir}, "one executable"},
	} {
		_, err := runUI(t, append([]string{"panel", "check"}, tc.args...)...)
		require.ErrorContains(t, err, tc.want, "%v", tc.args)
	}
}

func requireNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("the example extension uses Node.js")
	}
}

func TestPanelTemplateTrial(t *testing.T) {
	requireNode(t)
	dir := panelSource(t)
	bundle := filepath.Join(dir, "reviews")
	original, workspace := t.TempDir(), t.TempDir()
	t.Setenv("KODELET_BASE_PATH", original)
	template, err := trialTemplate(t.Context(), workspace, bundle, "reviews")
	require.NoError(t, err)
	assert.DirExists(t, filepath.Join(workspace, "state/extensions/data/reviews"))
	assert.NoDirExists(t, filepath.Join(original, "extensions"))
	assert.Equal(t, original, os.Getenv("KODELET_BASE_PATH"))
	assert.Equal(t, "reviews/reviews", template.ID)
	var report panelReport
	p, err := newPanelProject(t.Context(), t.TempDir(), template, filepath.Join(dir, "data.json"), &report)
	require.NoError(t, err)
	defer p.close()
	assert.Equal(t, []string{"reviews"}, report.Collections)
	require.Len(t, report.Sidebar, 1)
	rows := report.Sidebar[0].Rows
	require.Len(t, rows, 2)
	assert.Equal(t, "copy", rows[0].ID)
	assert.Equal(t, "Proof the mobile layout", rows[1].Label)
	items, err := p.load(t.Context(), "reviews")
	require.NoError(t, err)
	assert.Contains(t, string(items), "Update the site map")
	require.Error(t, p.replay(t.Context(), []json.RawMessage{
		json.RawMessage(`{"change":"update","collection":"reviews","id":"copy","data":{"status":"typo"}}`),
	}))
	require.NoError(t, p.replay(t.Context(), []json.RawMessage{
		json.RawMessage(`{"change":"delete","collection":"reviews","id":"copy"}`),
		json.RawMessage(`{"change":"create","collection":"reviews","id":"new","data":{"title":"New","status":"pending"}}`),
		json.RawMessage(`{"change":"openLink","url":"https://example.org"}`),
	}))
	after, err := p.sidebar(t.Context())
	require.NoError(t, err)
	require.Len(t, after[0].Rows, 2)
	assert.Equal(t, "new", after[0].Rows[1].ID)

	_, err = runUI(t, "panel", "check", "--extension", bundle, "--fixture", filepath.Join(dir, "data.json"), "--item", "map")
	require.ErrorContains(t, err, "not in the filtered sidebar")
	_, err = trialTemplate(t.Context(), t.TempDir(), bundle, "unknown")
	require.ErrorContains(t, err, "reviews/reviews")
	_, err = runUI(t, "panel", "check", "--extension", bundle, "--site", "not-declared.org")
	require.ErrorContains(t, err, "does not declare")
}

func TestTrialDiscoversOnlyExplicitExtension(t *testing.T) {
	requireNode(t)
	dir := panelSource(t)
	source, err := os.ReadFile(filepath.Join(dir, "reviews/kodelet-extension-reviews"))
	require.NoError(t, err)
	code := strings.Replace(string(source), `readFileSync(join(__dirname, "panel.html"), "utf8")`, `"<p>One</p>"`, 1)
	code = strings.Replace(code, "[template]", `[template, { ...template, name: "two" }]`, 1)
	file := filepath.Join(dir, "kodelet-extension-standalone")
	require.NoError(t, os.WriteFile(file, []byte(code), 0o700))
	other := filepath.Join(dir, "kodelet-extension-unrelated")
	marker := filepath.Join(dir, "unrelated-ran")
	require.NoError(t, os.WriteFile(other, []byte("#!/bin/sh\ntouch \""+marker+"\"\nexit 1\n"), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = trialTemplate(t.Context(), t.TempDir(), dir, "")
	require.ErrorContains(t, err, "one executable")
	_, err = trialTemplate(t.Context(), t.TempDir(), file, "")
	require.ErrorContains(t, err, "standalone/reviews, standalone/two")
	template, err := trialTemplate(t.Context(), t.TempDir(), file, "standalone/two")
	require.NoError(t, err)
	assert.Equal(t, "two", template.Name)
	assert.NoFileExists(t, marker)
	code = strings.Replace(code, `name: "two"`, `name: "reviews"`, 1)
	require.NoError(t, os.WriteFile(file, []byte(code), 0o700))
	_, err = trialTemplate(t.Context(), t.TempDir(), file, "reviews")
	require.ErrorContains(t, err, "another template has this name")
}

func TestPanelCheckInChrome(t *testing.T) {
	chrome := os.Getenv("KODELET_BROWSER_TEST_EXECUTABLE")
	if chrome == "" {
		t.Skip("set KODELET_BROWSER_TEST_EXECUTABLE to try the example in Chrome")
	}
	requireNode(t)
	t.Setenv("KODELET_BROWSER_EXECUTABLE", chrome)
	t.Setenv("KODELET_SERVER", "http://127.0.0.1:1")
	dir := panelSource(t)
	run := func(fails bool, args ...string) panelReport {
		t.Helper()
		cmd := newUICommand()
		var out, log bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&log)
		cmd.SetArgs(append([]string{"panel", "check", "--out", dir}, args...))
		err := cmd.ExecuteContext(t.Context())
		if fails {
			require.Error(t, err)
		} else {
			require.NoError(t, err, "%s %s", log.String(), out.String())
		}
		var report panelReport
		require.NoError(t, json.Unmarshal(out.Bytes(), &report), "%s", out.String())
		assert.FileExists(t, report.Screenshot)
		return report
	}
	report := run(false, "--extension", filepath.Join(dir, "reviews"), "--template", "reviews",
		"--fixture", filepath.Join(dir, "data.json"), "--item", "proof", "--script", filepath.Join(dir, "approve.js"),
		"--dark", "--beside-chat", "--width", "360")
	assert.JSONEq(t, `{"linked":"proof","remaining":"1"}`, string(report.Result))
	require.Len(t, report.Sidebar, 1)
	assert.Len(t, report.Sidebar[0].Rows, 2)
	require.Len(t, report.SidebarAfter, 1)
	assert.Len(t, report.SidebarAfter[0].Rows, 1)
	image, err := os.ReadFile(report.Screenshot)
	require.NoError(t, err)
	cfg, err := png.DecodeConfig(bytes.NewReader(image))
	require.NoError(t, err)
	assert.Equal(t, 800, cfg.Width)
	page := filepath.Join(dir, "reviews/panel.html")
	plain := run(false, page)
	assert.Empty(t, plain.Template)
	assert.NotEqual(t, report.Screenshot, plain.Screenshot)
	failed := run(true, page, "--script", filepath.Join(dir, "approve.js"))
	assert.Contains(t, strings.Join(failed.Errors, " "), "No linked review")
}
