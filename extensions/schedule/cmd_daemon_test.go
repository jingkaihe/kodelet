package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeServices struct {
	serviceManager
	status serviceStatus
	spec   *serviceSpec
}

func (f *fakeServices) Describe() string       { return "test service" }
func (f *fakeServices) DefinitionPath() string { return "/test/service" }

func (f *fakeServices) Install(_ context.Context, spec serviceSpec) ([]string, error) {
	f.spec = &spec
	return []string{"advice for the user"}, nil
}

func (f *fakeServices) Status(context.Context) (serviceStatus, error) { return f.status, nil }

func TestDaemonInstallReplacesOnlyAnInstalledDaemon(t *testing.T) {
	tc := newTestCLI(t)
	services := &fakeServices{}
	tc.services = services
	config := filepath.Join(t.TempDir(), "schedule.yaml")
	require.NoError(t, os.WriteFile(config, []byte("poll_interval: 1m\n"), 0o600))
	t.Setenv("KODELET_SCHEDULE_CONFIG", config)
	t.Setenv("ANTHROPIC_API_KEY", "secret")

	const dbName = "other.db"
	base := os.Getenv("KODELET_BASE_PATH")
	db := filepath.Join(base, "schedule", dbName)
	require.NoError(t, os.MkdirAll(filepath.Dir(db), 0o700))
	lock, err := acquireDaemonLock(db)
	require.NoError(t, err)
	defer lock.Close()

	args := []string{"daemon", "install", "--db", dbName}
	assert.ErrorContains(t, tc.execute(t, args...), "another schedule daemon is already running")
	assert.Nil(t, services.spec)

	services.status = serviceStatus{Installed: true, Running: true}
	require.NoError(t, tc.execute(t, args...), "reinstalling restarts the service that holds the lock")
	require.NotNil(t, services.spec)
	spec := services.spec
	assert.Equal(t, []string{"daemon", "run"}, spec.Args)
	assert.True(t, filepath.IsAbs(spec.Executable))
	assert.Equal(t, map[string]string{
		"KODELET_BASE_PATH":       base,
		"KODELET_SCHEDULE_CONFIG": config,
		"KODELET_SCHEDULE_DB":     dbName,
	}, spec.Env)
	assert.Contains(t, tc.out.String(), "advice for the user")
}

func TestDaemonStatusCommand(t *testing.T) {
	store, path := newTestStore(t)
	require.NoError(t, store.SaveHeartbeat(t.Context(), DaemonStatus{
		PID: 7, StartedAt: time.Now(), HeartbeatAt: time.Now(), PollInterval: 30 * time.Second,
		Environment: "login shell /bin/zsh", EnvironmentWarning: `kodelet executable "kodelet" not found on PATH`,
	}))
	tc := newTestCLI(t)
	t.Setenv("KODELET_SCHEDULE_DB", path)
	services := &fakeServices{status: serviceStatus{Installed: true, Running: true, State: "active (running), enabled", PID: 7}}
	tc.services = services

	require.NoError(t, tc.execute(t, "daemon", "status"))
	assert.Contains(t, tc.out.String(), "Daemon:      running, PID 7, last heartbeat ")
	assert.Contains(t, tc.out.String(), "Environment: login shell /bin/zsh\n")
	assert.Contains(t, tc.out.String(), "Warning:     the task scheduler is running, but kodelet executable")

	services.status.PID = 8
	require.NoError(t, tc.execute(t, "daemon", "status"))
	assert.Contains(t, tc.out.String(), "Daemon:      starting, PID 8 has not reported yet\n")
	assert.NotContains(t, tc.out.String(), "Warning:", "the previous daemon's warning no longer applies")
}

func TestDaemonEnvCommandHidesValues(t *testing.T) {
	tc := newTestCLI(t)
	tc.env = runEnvironment{
		Source:  "login shell /bin/zsh",
		Kodelet: "/home/alice/bin/kodelet",
		Vars:    map[string]string{"PATH": "/home/alice/bin:/usr/bin", "API_KEY": "hunter2"},
	}
	require.NoError(t, tc.execute(t, "daemon", "env"))
	assert.Contains(t, tc.out.String(), "kodelet: /home/alice/bin/kodelet\nPATH:    /home/alice/bin:/usr/bin\n")
	assert.Contains(t, tc.out.String(), "  API_KEY\n")
	assert.NotContains(t, tc.out.String(), "hunter2")

	require.NoError(t, tc.execute(t, "daemon", "env", "--json"))
	var decoded struct {
		Path      string   `json:"path"`
		Variables []string `json:"variables"`
	}
	require.NoError(t, json.Unmarshal(tc.out.Bytes(), &decoded))
	assert.Equal(t, tc.env.Vars["PATH"], decoded.Path)
	assert.Equal(t, []string{"API_KEY", "PATH"}, decoded.Variables)
	assert.NotContains(t, tc.out.String(), "hunter2")
}

func TestDaemonDumpEnvIgnoresTheConfigFile(t *testing.T) {
	tc := newTestCLI(t)
	t.Setenv("KODELET_SCHEDULE_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))
	value := "multi\nline containing the " + testMarker + " marker"
	t.Setenv("SCHEDULE_TEST_VALUE", value)

	require.NoError(t, tc.execute(t, "daemon", "dump-env", "--marker", testMarker))
	vars, ok := parseMarkedEnvironment(tc.out.Bytes(), testMarker)
	require.True(t, ok)
	assert.Equal(t, value, vars["SCHEDULE_TEST_VALUE"])
	assert.Error(t, tc.execute(t, "daemon", "dump-env", "--marker", "bad"))
}
