package main

import (
	"context"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCommands records commands and answers them with respond.
type fakeCommands struct {
	calls   []string
	respond func(call string) (string, error)
}

func (f *fakeCommands) run(_ context.Context, _ []string, name string, args ...string) (string, error) {
	call := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, call)
	if f.respond == nil {
		return "", nil
	}
	return f.respond(call)
}

var testSpec = serviceSpec{
	Executable: "/home/alice/my bin/kodelet-extension-schedule",
	Args:       []string{"daemon", "run"},
	Env:        map[string]string{"KODELET_BASE_PATH": `/home/alice/100% "$x"`},
}

func TestRenderSystemdUnit(t *testing.T) {
	unit, err := renderSystemdUnit(testSpec)
	require.NoError(t, err)
	assert.Contains(t, unit, "\nExecStart=\"/home/alice/my bin/kodelet-extension-schedule\" \"daemon\" \"run\"\n")
	assert.Contains(t, unit, "\nEnvironment=\"KODELET_BASE_PATH=/home/alice/100%% \\\"$x\\\"\"\n", "% is escaped everywhere, $ only in commands")
	assert.Contains(t, unit, "\nKillMode=process\n", "stopping the service must not stop a Kodelet server it started")
	assert.Contains(t, unit, "\nRestart=on-failure\n")
	assert.Contains(t, unit, "\nWantedBy=default.target\n")
	assert.NotContains(t, unit, `Environment="PATH=`)
	assert.Equal(t, `"a$$b"`, systemdQuote("a$b", true))
}

func TestRenderLaunchdPlist(t *testing.T) {
	plist, err := renderLaunchdPlist("dev.kodelet.schedule", "/Users/alice/.kodelet/logs/schedule-daemon.log", serviceSpec{
		Executable: "/opt/homebrew/bin/kodelet-extension-schedule",
		Args:       []string{"daemon", "run"},
		Env:        map[string]string{"KODELET_SCHEDULE_DB": "/data/a&b<c>.db"},
	})
	require.NoError(t, err)
	decoder := xml.NewDecoder(strings.NewReader(plist))
	decoder.Strict = false
	var text []string
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		if data, ok := token.(xml.CharData); ok && strings.TrimSpace(string(data)) != "" {
			text = append(text, string(data))
		}
	}
	assert.Equal(t, []string{
		"Label", "dev.kodelet.schedule",
		"ProgramArguments", "/opt/homebrew/bin/kodelet-extension-schedule", "daemon", "run",
		"EnvironmentVariables", "KODELET_SCHEDULE_DB", "/data/a&b<c>.db",
		"RunAtLoad", "KeepAlive",
		"StandardOutPath", "/Users/alice/.kodelet/logs/schedule-daemon.log",
		"StandardErrorPath", "/Users/alice/.kodelet/logs/schedule-daemon.log",
	}, text)
}

func newTestSystemd(t *testing.T, commands *fakeCommands) *systemdManager {
	return &systemdManager{
		unit: "kodelet-schedule.service",
		path: filepath.Join(t.TempDir(), "systemd", "user", "kodelet-schedule.service"),
		user: "alice",
		run:  commands.run,
	}
}

func TestSystemdInstall(t *testing.T) {
	commands := &fakeCommands{respond: func(call string) (string, error) {
		if strings.HasPrefix(call, "loginctl") {
			return "no", nil
		}
		return "", nil
	}}
	m := newTestSystemd(t, commands)

	advice, err := m.Install(t.Context(), testSpec)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"systemctl --user show-environment",
		"systemctl --user daemon-reload",
		"systemctl --user enable kodelet-schedule.service",
		"systemctl --user restart kodelet-schedule.service",
		"loginctl show-user alice --property=Linger --value",
	}, commands.calls)
	require.Len(t, advice, 1)
	assert.Contains(t, advice[0], "sudo loginctl enable-linger alice")
	written, err := os.ReadFile(m.path)
	require.NoError(t, err)
	unit, err := renderSystemdUnit(testSpec)
	require.NoError(t, err)
	assert.Equal(t, unit, string(written))
}

func TestSystemdInstallRequiresAUserManager(t *testing.T) {
	commands := &fakeCommands{respond: func(string) (string, error) {
		return "", errors.New("Failed to connect to bus: No medium found")
	}}
	m := newTestSystemd(t, commands)

	_, err := m.Install(t.Context(), testSpec)
	assert.ErrorContains(t, err, "systemd user services are not available")
	assert.NoFileExists(t, m.path)
}

func TestSystemdStatusAndControl(t *testing.T) {
	commands := &fakeCommands{respond: func(call string) (string, error) {
		return "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=812\nUnitFileState=enabled", nil
	}}
	m := newTestSystemd(t, commands)
	assert.ErrorContains(t, m.Start(t.Context()), "not installed")

	require.NoError(t, os.MkdirAll(filepath.Dir(m.path), 0o755))
	require.NoError(t, os.WriteFile(m.path, nil, 0o644))
	status, err := m.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, serviceStatus{Installed: true, Running: true, State: "active (running), enabled", PID: 812}, status)

	commands.calls = nil
	require.NoError(t, m.Restart(t.Context()))
	require.NoError(t, m.Uninstall(t.Context()))
	assert.Equal(t, []string{
		"systemctl --user restart kodelet-schedule.service",
		"systemctl --user disable --now kodelet-schedule.service",
		"systemctl --user daemon-reload",
	}, commands.calls)
	assert.NoFileExists(t, m.path)
}

// fakeLaunchd answers launchctl like launchd, which forgets an agent once it
// is booted out.
func fakeLaunchd(loaded *bool) *fakeCommands {
	return &fakeCommands{respond: func(call string) (string, error) {
		switch {
		case strings.HasPrefix(call, "launchctl print"):
			if !*loaded {
				return "", errors.New("Could not find service")
			}
			return "gui/501/dev.kodelet.schedule = {\n\tstate = running\n\tpid = 4242\n\tsubsystem = {\n\t\tstate = idle\n\t}\n}", nil
		case strings.HasPrefix(call, "launchctl bootout"):
			*loaded = false
		case strings.HasPrefix(call, "launchctl bootstrap"):
			*loaded = true
		}
		return "", nil
	}}
}

func newTestLaunchd(t *testing.T, commands *fakeCommands) *launchdManager {
	dir := t.TempDir()
	return &launchdManager{
		label:        "dev.kodelet.schedule",
		plist:        filepath.Join(dir, "LaunchAgents", "dev.kodelet.schedule.plist"),
		logPath:      filepath.Join(dir, "logs", "schedule-daemon.log"),
		uid:          501,
		run:          commands.run,
		pollInterval: 1,
	}
}

func TestLaunchdInstallReloadsTheAgent(t *testing.T) {
	loaded := true
	commands := fakeLaunchd(&loaded)
	m := newTestLaunchd(t, commands)

	_, err := m.Install(t.Context(), testSpec)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"launchctl print gui/501/dev.kodelet.schedule",
		"launchctl bootout gui/501/dev.kodelet.schedule",
		"launchctl print gui/501/dev.kodelet.schedule",
		"launchctl enable gui/501/dev.kodelet.schedule",
		"launchctl bootstrap gui/501 " + m.plist,
	}, commands.calls)
	assert.FileExists(t, m.plist)
	assert.DirExists(t, filepath.Dir(m.logPath))

	status, err := m.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, serviceStatus{Installed: true, Running: true, State: "loaded, running", PID: 4242}, status)
}

func TestLaunchdControl(t *testing.T) {
	loaded := false
	commands := fakeLaunchd(&loaded)
	m := newTestLaunchd(t, commands)
	assert.ErrorContains(t, m.Stop(t.Context()), "not installed")
	_, err := m.Install(t.Context(), testSpec)
	require.NoError(t, err)

	commands.calls = nil
	require.NoError(t, m.Restart(t.Context()))
	require.NoError(t, m.Stop(t.Context()))
	require.NoError(t, m.Start(t.Context()))
	require.NoError(t, m.Uninstall(t.Context()))
	assert.Equal(t, []string{
		"launchctl print gui/501/dev.kodelet.schedule",
		"launchctl kickstart -k gui/501/dev.kodelet.schedule",
		"launchctl print gui/501/dev.kodelet.schedule",
		"launchctl bootout gui/501/dev.kodelet.schedule",
		"launchctl print gui/501/dev.kodelet.schedule",
		"launchctl print gui/501/dev.kodelet.schedule",
		"launchctl bootstrap gui/501 " + m.plist,
		"launchctl print gui/501/dev.kodelet.schedule",
		"launchctl bootout gui/501/dev.kodelet.schedule",
		"launchctl print gui/501/dev.kodelet.schedule",
	}, commands.calls)
	assert.NoFileExists(t, m.plist)
	status, err := m.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, serviceStatus{State: "not installed"}, status)
}

func TestServiceSuffix(t *testing.T) {
	assert.Empty(t, serviceSuffix("/home/alice/.kodelet", "/home/alice"))
	assert.Empty(t, serviceSuffix("/home/alice/.kodelet/", "/home/alice"))
	suffix := serviceSuffix("/tmp/isolated", "/home/alice")
	assert.Regexp(t, `^-[0-9a-f]{8}$`, suffix)
	assert.Equal(t, suffix, serviceSuffix("/tmp/isolated", "/home/alice"))
}
