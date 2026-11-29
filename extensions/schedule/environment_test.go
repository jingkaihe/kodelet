package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMarker = "0123456789abcdef0123456789abcdef"

// TestHelperDumpEnvironment is not a test: fake login shells run the test
// binary with this test selected to print the marked environment.
func TestHelperDumpEnvironment(t *testing.T) {
	marker := os.Getenv("SCHEDULE_TEST_DUMP_MARKER")
	if marker == "" {
		t.Skip("helper process")
	}
	_ = dumpEnvironment(os.Stdout, marker)
	os.Exit(0)
}

func helperDump(t *testing.T) func(marker string) string {
	self, err := os.Executable()
	require.NoError(t, err)
	return func(marker string) string {
		return "SCHEDULE_TEST_DUMP_MARKER=" + marker + " '" + self + "' -test.run='^TestHelperDumpEnvironment$'"
	}
}

// fakeShell writes a login shell that runs body, with $4 as the -c command.
func fakeShell(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fakesh")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	return path
}

func TestParseMarkedEnvironment(t *testing.T) {
	m := testMarker
	for _, tt := range []struct {
		name, output string
		want         map[string]string
	}{
		{"noise around", "Welcome!\n" + m + `{"A":"1"}` + m + "\nbye\n", map[string]string{"A": "1"}},
		{"echoed command", "+ dump --marker " + m + "\n" + m + `{"A":"1"}` + m, map[string]string{"A": "1"}},
		{"incomplete", "noise " + m + `{"A":"1"}`, nil},
		{"not an object", m + " not json " + m, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			vars, ok := parseMarkedEnvironment([]byte(tt.output), m)
			assert.Equal(t, tt.want != nil, ok)
			assert.Equal(t, tt.want, vars)
		})
	}
}

func TestReadShellEnvironmentStartsLikeAFreshLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SCHEDULE_TEST_CANARY", "from the daemon")
	shell := fakeShell(t, `
echo "rc banner"
echo "rc noise" >&2
pwd > "$HOME/cwd"
export FROM_RC=yes
export PATH="/rc/bin:$PATH"
eval "$4"
echo "logout noise"`)

	vars, err := readShellEnvironment(t.Context(), shell, helperDump(t), 10*time.Second)
	require.NoError(t, err)
	assert.Equal(t, "yes", vars["FROM_RC"])
	assert.True(t, strings.HasPrefix(vars["PATH"], "/rc/bin:"), vars["PATH"])
	assert.Equal(t, home, vars["HOME"])
	assert.Equal(t, shell, vars["SHELL"])
	assert.Equal(t, "dumb", vars["TERM"])
	assert.Equal(t, "1", vars[resolvingEnvVar])
	assert.NotContains(t, vars, "SCHEDULE_TEST_CANARY", "the shell starts fresh, not from the daemon's environment")
	cwd, err := os.ReadFile(filepath.Join(home, "cwd"))
	require.NoError(t, err)
	resolvedHome, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)
	assert.Contains(t, []string{home, resolvedHome}, strings.TrimSpace(string(cwd)))
}

func TestReadShellEnvironmentStopsAtTheClosingMarker(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// A background process keeps stdout open, and the shell lingers after
	// printing the environment.
	shell := fakeShell(t, `
sleep 30 &
echo $! > "$HOME/background.pid"
eval "$4"
sleep 30`)

	start := time.Now()
	vars, err := readShellEnvironment(t.Context(), shell, helperDump(t), 20*time.Second)
	require.NoError(t, err)
	assert.NotEmpty(t, vars)
	assert.Less(t, time.Since(start), 10*time.Second)

	data, err := os.ReadFile(filepath.Join(home, "background.pid"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, 5*time.Second, 50*time.Millisecond, "the shell's process group is killed")
}

func TestReadShellEnvironmentTimesOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	shell := fakeShell(t, `sleep 30; eval "$4"`)

	start := time.Now()
	_, err := readShellEnvironment(t.Context(), shell, helperDump(t), 300*time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out after 300ms")
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestReadShellEnvironmentNeverReportsOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	shell := fakeShell(t, `echo "API_KEY=hunter2"; exit 3`)

	_, err := readShellEnvironment(t.Context(), shell, helperDump(t), 10*time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited before printing its environment: exit status 3")
	assert.NotContains(t, err.Error(), "hunter2")
}

func writeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755))
	return path
}

func TestResolveRunEnvironment(t *testing.T) {
	loginBin := t.TempDir()
	kodelet := writeExecutable(t, loginBin, "kodelet")
	t.Setenv("PATH", t.TempDir())
	login := func(context.Context) (string, map[string]string, error) {
		return "/bin/zsh", map[string]string{
			"PATH": loginBin + ":/usr/bin", "API_KEY": "from-zshrc", "GOPATH": "/go",
			"PWD": "/home/alice", "SHLVL": "2", "TERM": "dumb", resolvingEnvVar: "1",
		}, nil
	}

	env := resolveRunEnvironment(t.Context(), environmentSettings{
		LoginShell: true,
		Env:        map[string]string{"GOPATH": "/override"},
	}, "kodelet", login)
	assert.Equal(t, map[string]string{"PATH": loginBin + ":/usr/bin", "API_KEY": "from-zshrc", "GOPATH": "/override"}, env.Vars)
	assert.Equal(t, "login shell /bin/zsh, with 1 from the env setting", env.Source)
	assert.Equal(t, kodelet, env.Kodelet, "kodelet is looked up on the login shell's PATH")
	assert.Empty(t, env.Warning)

	env = resolveRunEnvironment(t.Context(), environmentSettings{LoginShell: true, Vars: []string{"PATH"}}, "kodelet", login)
	assert.Equal(t, map[string]string{"PATH": loginBin + ":/usr/bin"}, env.Vars)
	assert.Equal(t, "login shell /bin/zsh (PATH only)", env.Source)
}

func TestResolveRunEnvironmentFallsBackToTheDaemonEnvironment(t *testing.T) {
	daemonBin := t.TempDir()
	kodelet := writeExecutable(t, daemonBin, "kodelet")
	t.Setenv("PATH", daemonBin)
	failing := func(context.Context) (string, map[string]string, error) {
		return "/bin/zsh", nil, errors.New("/bin/zsh timed out after 10s")
	}

	env := resolveRunEnvironment(t.Context(), environmentSettings{LoginShell: true}, "kodelet", failing)
	assert.Empty(t, env.Vars)
	assert.Equal(t, kodelet, env.Kodelet)
	assert.Contains(t, env.Warning, "could not read the login shell environment (/bin/zsh timed out after 10s)")

	called := false
	off := func(context.Context) (string, map[string]string, error) {
		called = true
		return "", nil, nil
	}
	env = resolveRunEnvironment(t.Context(), environmentSettings{}, "kodelet", off)
	assert.False(t, called)
	assert.Equal(t, "task scheduler environment (login_shell_env is off)", env.Source)
	assert.Empty(t, env.Warning)
}

func TestResolveRunEnvironmentReportsAMissingKodelet(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	none := func(context.Context) (string, map[string]string, error) {
		return "/bin/zsh", map[string]string{"PATH": "relative/bin:" + t.TempDir()}, nil
	}

	env := resolveRunEnvironment(t.Context(), environmentSettings{LoginShell: true}, "kodelet", none)
	assert.Empty(t, env.Kodelet)
	assert.Equal(t, `kodelet executable "kodelet" not found on PATH; set kodelet in the schedule config`, env.KodeletError)
	assert.Equal(t, env.KodeletError, env.Warning)

	dir := t.TempDir()
	explicit := writeExecutable(t, dir, "my-kodelet")
	env = resolveRunEnvironment(t.Context(), environmentSettings{LoginShell: true}, explicit, none)
	assert.Equal(t, explicit, env.Kodelet, "a path is used as is")

	notExecutable := filepath.Join(dir, "plain")
	require.NoError(t, os.WriteFile(notExecutable, nil, 0o644))
	env = resolveRunEnvironment(t.Context(), environmentSettings{LoginShell: true}, notExecutable, none)
	assert.Contains(t, env.KodeletError, "is not executable")
}

func TestEnvironmentStateRetriesWithBackoff(t *testing.T) {
	calls := 0
	state := newEnvironmentState(func(context.Context) runEnvironment {
		calls++
		if calls < 3 {
			return runEnvironment{Warning: "shell failed"}
		}
		return runEnvironment{Source: "login shell /bin/zsh", Kodelet: "/bin/kodelet"}
	}, slog.New(slog.DiscardHandler))
	now := daemonDue

	for _, step := range []struct {
		after time.Duration
		calls int
	}{
		{0, 1},
		{30 * time.Second, 1},
		{61 * time.Second, 2},
		{2 * time.Minute, 2},
		{4 * time.Minute, 3},
		{time.Hour, 3},
	} {
		state.Refresh(t.Context(), now.Add(step.after))
		assert.Equal(t, step.calls, calls, "after %s", step.after)
	}
	assert.Equal(t, "login shell /bin/zsh", state.Current().Source)
}

func TestDumpEnvironment(t *testing.T) {
	var out bytes.Buffer
	assert.Error(t, dumpEnvironment(&out, "short"))
	t.Setenv("HOLDS_THE_MARKER", "before "+testMarker+" after")
	require.NoError(t, dumpEnvironment(&out, testMarker))
	assert.Equal(t, 2, strings.Count(out.String(), testMarker))
	vars, ok := parseMarkedEnvironment(out.Bytes(), testMarker)
	require.True(t, ok)
	assert.Equal(t, "before "+testMarker+" after", vars["HOLDS_THE_MARKER"])
}

func TestReadEnvironmentFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "environment")
	require.NoError(t, os.WriteFile(path, []byte(`# comment
PATH="/usr/local/bin:/usr/bin:/snap/bin"
export http_proxy='http://proxy:3128'
not a variable
`), 0o644))
	assert.Equal(t, map[string]string{
		"PATH":       "/usr/local/bin:/usr/bin:/snap/bin",
		"http_proxy": "http://proxy:3128",
	}, readEnvironmentFile(path))
	assert.Empty(t, readEnvironmentFile(filepath.Join(t.TempDir(), "missing")))
}
