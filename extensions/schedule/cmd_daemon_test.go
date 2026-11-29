package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeServices struct {
	status serviceStatus
	spec   *serviceSpec
	calls  []string
}

func (f *fakeServices) Describe() string       { return "test service" }
func (f *fakeServices) DefinitionPath() string { return "/test/service" }

func (f *fakeServices) Install(_ context.Context, spec serviceSpec) ([]string, error) {
	f.spec = &spec
	return []string{"advice for the user"}, nil
}

func (f *fakeServices) Uninstall(context.Context) error { return f.record("uninstall") }
func (f *fakeServices) Start(context.Context) error     { return f.record("start") }
func (f *fakeServices) Stop(context.Context) error      { return f.record("stop") }
func (f *fakeServices) Restart(context.Context) error   { return f.record("restart") }

func (f *fakeServices) Status(context.Context) (serviceStatus, error) { return f.status, nil }

func (f *fakeServices) Logs(_ context.Context, w io.Writer) error {
	_, err := io.WriteString(w, "log line\n")
	return err
}

func (f *fakeServices) record(call string) error {
	f.calls = append(f.calls, call)
	return nil
}

func TestDaemonRunAndLegacyDaemonShareSettings(t *testing.T) {
	tc := newTestCLI(t)
	require.NoError(t, tc.execute(t, "daemon", "run", "--concurrency", "5", "--kodelet", "/opt/kodelet"))
	require.NotNil(t, tc.daemon)
	assert.Equal(t, 5, tc.daemon.Config.Concurrency)
	assert.Equal(t, "/opt/kodelet", tc.daemon.Kodelet)
	assert.True(t, tc.daemon.Environment.LoginShell, "the login shell is read by default")
	assert.Empty(t, tc.errOut.String())

	require.NoError(t, tc.execute(t, "daemon", "--concurrency", "6"))
	require.NotNil(t, tc.daemon)
	assert.Equal(t, 6, tc.daemon.Config.Concurrency)
	assert.Contains(t, tc.errOut.String(), `use "daemon run"`)
}

func TestDaemonEnvironmentSettings(t *testing.T) {
	tc := newTestCLI(t)
	config := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(config, []byte(`
login_shell_env: false
login_shell_env_vars: [PATH, GOPATH]
env:
  - PATH=/opt/bin:/usr/bin
  - GREETING=a=b
`), 0o600))
	require.NoError(t, tc.execute(t, "daemon", "run", "--config", config))
	require.NotNil(t, tc.daemon)
	assert.Equal(t, environmentSettings{
		Vars: []string{"PATH", "GOPATH"},
		Env:  map[string]string{"PATH": "/opt/bin:/usr/bin", "GREETING": "a=b"},
	}, tc.daemon.Environment)

	for body, want := range map[string]string{
		"env:\n  PATH: /opt/bin\n":       "invalid env: expected a list of NAME=value entries",
		"env: [\"no value\"]\n":          `invalid env entry "no value"`,
		"login_shell_env_vars: [1BAD]\n": `"1BAD" is not a variable name`,
		"login_shell_env: sometimes\n":   "invalid login_shell_env",
	} {
		require.NoError(t, os.WriteFile(config, []byte(body), 0o600))
		assert.ErrorContains(t, tc.execute(t, "daemon", "run", "--config", config), want)
		assert.Nil(t, tc.daemon)
	}
}

func TestDaemonInstallWritesOnlySharedSettings(t *testing.T) {
	tc := newTestCLI(t)
	tc.services = &fakeServices{}
	config := filepath.Join(t.TempDir(), "schedule.yaml")
	require.NoError(t, os.WriteFile(config, []byte("poll_interval: 1m\n"), 0o600))
	t.Setenv("KODELET_SCHEDULE_CONFIG", config)
	t.Setenv("ANTHROPIC_API_KEY", "secret")

	require.NoError(t, tc.execute(t, "daemon", "install", "--db", "other.db"))
	require.NotNil(t, tc.services.spec)
	spec := tc.services.spec
	assert.Equal(t, []string{"daemon", "run"}, spec.Args)
	assert.True(t, filepath.IsAbs(spec.Executable))
	assert.Equal(t, map[string]string{
		"KODELET_BASE_PATH":       os.Getenv("KODELET_BASE_PATH"),
		"KODELET_SCHEDULE_CONFIG": config,
		"KODELET_SCHEDULE_DB":     "other.db",
	}, spec.Env)
	assert.Contains(t, tc.out.String(), "Installed and started the test service.")
	assert.Contains(t, tc.out.String(), "advice for the user")
}

func TestDaemonInstallRefusesWhileAnotherDaemonRuns(t *testing.T) {
	tc := newTestCLI(t)
	tc.services = &fakeServices{}
	path := filepath.Join(os.Getenv("KODELET_BASE_PATH"), "schedule", "schedule.db")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	lock, err := acquireDaemonLock(path)
	require.NoError(t, err)
	defer lock.Close()

	assert.ErrorContains(t, tc.execute(t, "daemon", "install"), "another schedule daemon is already running")
	assert.Nil(t, tc.services.spec)

	tc.services.status = serviceStatus{Installed: true, Running: true}
	require.NoError(t, tc.execute(t, "daemon", "install"), "reinstalling restarts the service that holds the lock")
}

func TestDaemonServiceCommands(t *testing.T) {
	tc := newTestCLI(t)
	tc.services = &fakeServices{}
	for _, command := range []string{"start", "stop", "restart", "uninstall"} {
		require.NoError(t, tc.execute(t, "daemon", command))
	}
	assert.Equal(t, []string{"start", "stop", "restart", "uninstall"}, tc.services.calls)
	require.NoError(t, tc.execute(t, "daemon", "logs"))
	assert.Equal(t, "log line\n", tc.out.String())
}

func TestDaemonStatusCommand(t *testing.T) {
	store, path := newTestStore(t)
	require.NoError(t, store.SaveHeartbeat(t.Context(), DaemonStatus{
		PID: 7, StartedAt: time.Now(), HeartbeatAt: time.Now(), PollInterval: 30 * time.Second,
		Environment: "login shell /bin/zsh", EnvironmentWarning: `kodelet executable "kodelet" not found on PATH`,
	}))
	tc := newTestCLI(t)
	t.Setenv("KODELET_SCHEDULE_DB", path)
	tc.services = &fakeServices{status: serviceStatus{Installed: true, Running: true, State: "active (running), enabled", PID: 7}}

	require.NoError(t, tc.execute(t, "daemon", "status"))
	out := tc.out.String()
	assert.Contains(t, out, "State:       active (running), enabled, PID 7\n")
	assert.Contains(t, out, "Daemon:      running, PID 7, last heartbeat ")
	assert.Contains(t, out, "Environment: login shell /bin/zsh\n")
	assert.Contains(t, out, "Warning:     the task scheduler is running, but kodelet executable")

	tc.services = &fakeServices{status: serviceStatus{Installed: true, Running: true, State: "active (running), enabled", PID: 8}}
	require.NoError(t, tc.execute(t, "daemon", "status"))
	out = tc.out.String()
	assert.Contains(t, out, "Daemon:      starting, PID 8 has not reported yet\n")
	assert.NotContains(t, out, "Warning:", "the previous daemon's warning no longer applies")
}

func TestDaemonEnvCommandHidesValues(t *testing.T) {
	tc := newTestCLI(t)
	tc.env = runEnvironment{
		Source:  "login shell /bin/zsh",
		Kodelet: "/home/alice/bin/kodelet",
		Vars:    map[string]string{"PATH": "/home/alice/bin:/usr/bin", "API_KEY": "hunter2"},
	}
	require.NoError(t, tc.execute(t, "daemon", "env"))
	out := tc.out.String()
	assert.Contains(t, out, "Source:  login shell /bin/zsh")
	assert.Contains(t, out, "kodelet: /home/alice/bin/kodelet\nPATH:    /home/alice/bin:/usr/bin\n")
	assert.Contains(t, out, "  API_KEY\n")
	assert.NotContains(t, out, "hunter2")

	require.NoError(t, tc.execute(t, "daemon", "env", "--json"))
	var decoded struct {
		Path      string   `json:"path"`
		Variables []string `json:"variables"`
	}
	require.NoError(t, json.Unmarshal(tc.out.Bytes(), &decoded))
	assert.Equal(t, []string{"API_KEY", "PATH"}, decoded.Variables)
	assert.NotContains(t, tc.out.String(), "hunter2")
}

func TestDaemonDumpEnvIgnoresTheConfigFile(t *testing.T) {
	tc := newTestCLI(t)
	t.Setenv("KODELET_SCHEDULE_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))
	t.Setenv("SCHEDULE_TEST_VALUE", "multi\nline")

	require.NoError(t, tc.execute(t, "daemon", "dump-env", "--marker", testMarker))
	vars, ok := parseMarkedEnvironment(tc.out.Bytes(), testMarker)
	require.True(t, ok)
	assert.Equal(t, "multi\nline", vars["SCHEDULE_TEST_VALUE"])
	assert.Error(t, tc.execute(t, "daemon", "dump-env", "--marker", "bad"))
}
