package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testSpec = serviceSpec{
	Executable: "/home/alice/$tools bin/kodelet-extension-schedule",
	Args:       []string{"daemon", "run"},
	Env:        map[string]string{"KODELET_BASE_PATH": `/home/alice/100% & "$x"`},
}

func newTestSystemd(t *testing.T, run commandRunner) *systemdManager {
	t.Helper()
	return &systemdManager{
		unit: "kodelet-schedule.service",
		path: filepath.Join(t.TempDir(), "systemd", "user", "kodelet-schedule.service"),
		user: "alice",
		run:  run,
	}
}

func TestSystemdServiceLifecycle(t *testing.T) {
	var calls []string
	m := newTestSystemd(t, func(_ context.Context, _ []string, name string, args ...string) (string, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		switch {
		case name == "loginctl":
			return "no", nil
		case strings.HasPrefix(call, "systemctl --user show kodelet-schedule.service "):
			return "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=812\nUnitFileState=enabled", nil
		default:
			calls = append(calls, call)
			return "", nil
		}
	})

	advice, err := m.Install(t.Context(), testSpec)
	require.NoError(t, err)
	require.Len(t, advice, 1)
	assert.Contains(t, advice[0], "sudo loginctl enable-linger alice")
	unit, err := os.ReadFile(m.path)
	require.NoError(t, err)
	assert.Contains(t, string(unit), `ExecStart="/home/alice/$$tools bin/kodelet-extension-schedule" "daemon" "run"`)
	assert.Contains(t, string(unit), `Environment="KODELET_BASE_PATH=/home/alice/100%% & \"$x\""`)
	assert.Contains(t, string(unit), "\nKillMode=process\n", "stopping the service must leave Kodelet running")
	assert.Contains(t, string(unit), "\nRestart=on-failure\n")

	status, err := m.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, serviceStatus{Installed: true, Running: true, State: "active (running), enabled", PID: 812}, status)
	require.NoError(t, m.Uninstall(t.Context()))
	assert.NoFileExists(t, m.path)
	assert.Equal(t, []string{
		"systemctl --user show-environment",
		"systemctl --user daemon-reload",
		"systemctl --user enable kodelet-schedule.service",
		"systemctl --user restart kodelet-schedule.service",
		"systemctl --user disable --now kodelet-schedule.service",
		"systemctl --user daemon-reload",
	}, calls)
}

func TestSystemdInstallRequiresAUserManager(t *testing.T) {
	m := newTestSystemd(t, func(context.Context, []string, string, ...string) (string, error) {
		return "", errors.New("Failed to connect to bus: No medium found")
	})
	_, err := m.Install(t.Context(), testSpec)
	assert.ErrorContains(t, err, "systemd user services are not available")
	assert.NoFileExists(t, m.path)
}

func TestLaunchdServiceLifecycle(t *testing.T) {
	dir := t.TempDir()
	loaded := true
	var changes []string
	m := &launchdManager{
		label:   "dev.kodelet.schedule",
		plist:   filepath.Join(dir, "LaunchAgents", "dev.kodelet.schedule.plist"),
		logPath: filepath.Join(dir, "logs", "schedule-daemon.log"),
		uid:     501,
		run: func(_ context.Context, _ []string, name string, args ...string) (string, error) {
			switch args[0] {
			case "print":
				if !loaded {
					return "", errors.New("Could not find service")
				}
				return "gui/501/dev.kodelet.schedule = {\n\tstate = running\n\tpid = 4242\n\tsubsystem = {\n\t\tstate = idle\n\t}\n}", nil
			case "bootout":
				loaded = false
			case "bootstrap":
				loaded = true
			}
			changes = append(changes, strings.Join(append([]string{name}, args...), " "))
			return "", nil
		},
	}

	_, err := m.Install(t.Context(), testSpec)
	require.NoError(t, err)
	plist, err := os.ReadFile(m.plist)
	require.NoError(t, err)
	assert.Contains(t, string(plist), "<string>"+testSpec.Executable+"</string>\n    <string>daemon</string>\n    <string>run</string>")
	assert.Contains(t, string(plist), "<string>/home/alice/100% &amp; ")
	assert.Contains(t, string(plist), "<key>KeepAlive</key>\n  <true/>")
	assert.Contains(t, string(plist), "<key>StandardOutPath</key>\n  <string>"+m.logPath+"</string>")

	status, err := m.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, serviceStatus{Installed: true, Running: true, State: "loaded, running", PID: 4242}, status)

	tc := newTestCLI(t)
	tc.services = m
	require.NoError(t, os.WriteFile(m.logPath, []byte("log line\n"), 0o600))
	require.NoError(t, tc.execute(t, "daemon", "logs"))
	assert.Equal(t, "log line\n", tc.out.String())
	for _, action := range []string{"restart", "stop", "start", "uninstall"} {
		require.NoError(t, tc.execute(t, "daemon", action), action)
	}
	assert.NoFileExists(t, m.plist)
	assert.Equal(t, []string{
		"launchctl bootout gui/501/dev.kodelet.schedule",
		"launchctl enable gui/501/dev.kodelet.schedule",
		"launchctl bootstrap gui/501 " + m.plist,
		"launchctl kickstart -k gui/501/dev.kodelet.schedule",
		"launchctl bootout gui/501/dev.kodelet.schedule",
		"launchctl bootstrap gui/501 " + m.plist,
		"launchctl bootout gui/501/dev.kodelet.schedule",
	}, changes)
}
