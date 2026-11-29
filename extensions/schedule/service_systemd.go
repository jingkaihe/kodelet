package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/pkg/errors"
)

// systemdManager runs the daemon as a user service, which starts with the
// user's service manager: at login, or at boot with lingering.
type systemdManager struct {
	unit string
	path string
	user string
	run  commandRunner
	env  []string
}

func (m *systemdManager) Describe() string {
	return "systemd user service " + m.unit
}

func (m *systemdManager) DefinitionPath() string {
	return m.path
}

func (m *systemdManager) systemctl(ctx context.Context, args ...string) (string, error) {
	return m.run(ctx, m.env, "systemctl", append([]string{"--user"}, args...)...)
}

func (m *systemdManager) Install(ctx context.Context, spec serviceSpec) ([]string, error) {
	if _, err := m.systemctl(ctx, "show-environment"); err != nil {
		return nil, errors.Wrap(err, "systemd user services are not available; run `kodelet-extension-schedule daemon run` under your own supervisor")
	}
	unit, err := renderSystemdUnit(spec)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(m.path, []byte(unit), 0o644); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", m.unit}, {"restart", m.unit}} {
		if _, err := m.systemctl(ctx, args...); err != nil {
			return nil, err
		}
	}
	var advice []string
	if linger, err := m.run(ctx, m.env, "loginctl", "show-user", m.user, "--property=Linger", "--value"); err == nil && strings.TrimSpace(linger) == "no" {
		advice = append(advice, fmt.Sprintf(
			"Lingering is off for %s, so the schedule daemon runs only while %s is logged in. To start it at boot and keep it running after logout, run: sudo loginctl enable-linger %s",
			m.user, m.user, m.user,
		))
	}
	return advice, nil
}

func (m *systemdManager) Uninstall(ctx context.Context) error {
	if _, err := os.Stat(m.path); err == nil {
		if _, err := m.systemctl(ctx, "disable", "--now", m.unit); err != nil {
			return err
		}
	}
	if err := os.Remove(m.path); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "failed to remove %s", m.path)
	}
	_, err := m.systemctl(ctx, "daemon-reload")
	return err
}

func (m *systemdManager) Start(ctx context.Context) error {
	return m.control(ctx, "start")
}

func (m *systemdManager) Stop(ctx context.Context) error {
	return m.control(ctx, "stop")
}

func (m *systemdManager) Restart(ctx context.Context) error {
	return m.control(ctx, "restart")
}

func (m *systemdManager) control(ctx context.Context, action string) error {
	if _, err := os.Stat(m.path); err != nil {
		return errors.Errorf("the schedule daemon is not installed; run `kodelet-extension-schedule daemon install`")
	}
	_, err := m.systemctl(ctx, action, m.unit)
	return err
}

func (m *systemdManager) Status(ctx context.Context) (serviceStatus, error) {
	status := serviceStatus{State: "not installed"}
	if _, err := os.Stat(m.path); err == nil {
		status.Installed = true
	}
	out, err := m.systemctl(ctx, "show", m.unit, "--property=LoadState,ActiveState,SubState,MainPID,UnitFileState")
	if err != nil {
		if status.Installed {
			return status, err
		}
		return status, nil
	}
	props := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			props[key] = value
		}
	}
	if !status.Installed && props["LoadState"] != "loaded" {
		return status, nil
	}
	status.State = fmt.Sprintf("%s (%s)", props["ActiveState"], props["SubState"])
	if enabled := props["UnitFileState"]; enabled != "" {
		status.State += ", " + enabled
	}
	status.PID, _ = strconv.Atoi(props["MainPID"])
	status.Running = props["ActiveState"] == "active" && status.PID > 0
	return status, nil
}

func (m *systemdManager) Logs(ctx context.Context, w io.Writer) error {
	out, err := m.run(ctx, m.env, "journalctl", "--user", "--unit", m.unit, "--lines", "200", "--no-pager")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, out)
	return err
}

var systemdUnit = template.Must(template.New("unit").Funcs(template.FuncMap{
	"arg":   func(s string) string { return systemdQuote(s, true) },
	"value": func(s string) string { return systemdQuote(s, false) },
}).Parse(`[Unit]
Description=Kodelet schedule daemon
Documentation=https://github.com/jingkaihe/kodelet/blob/main/extensions/schedule/README.md

[Service]
Type=simple
ExecStart={{range $i, $arg := .Command}}{{if $i}} {{end}}{{arg $arg}}{{end}}
{{- range $name, $value := .Env}}
Environment={{value (printf "%s=%s" $name $value)}}
{{- end}}
Restart=on-failure
RestartSec=5
# Stop only the daemon: a local Kodelet server it started, and the
# conversations running there, must outlive the service.
KillMode=process

[Install]
WantedBy=default.target
`))

func renderSystemdUnit(spec serviceSpec) (string, error) {
	var b strings.Builder
	err := systemdUnit.Execute(&b, spec)
	return b.String(), errors.Wrap(err, "failed to render the systemd unit")
}

// systemdQuote escapes specifiers (%) everywhere and variables ($) only in
// commands, where systemd expands them.
func systemdQuote(value string, command bool) string {
	pairs := []string{`\`, `\\`, `"`, `\"`, "%", "%%", "\n", `\n`}
	if command {
		pairs = append(pairs, "$", "$$")
	}
	return `"` + strings.NewReplacer(pairs...).Replace(value) + `"`
}

// systemdUserEnv sets XDG_RUNTIME_DIR, which systemctl --user needs and
// shells without a login session, such as su or sudo, lack.
func systemdUserEnv(env []string, uid int) []string {
	for _, entry := range env {
		if strings.HasPrefix(entry, "XDG_RUNTIME_DIR=") {
			return env
		}
	}
	dir := filepath.Join("/run/user", strconv.Itoa(uid))
	if _, err := os.Stat(filepath.Join(dir, "bus")); err != nil {
		return env
	}
	return append(slices.Clone(env), "XDG_RUNTIME_DIR="+dir)
}

func currentUsername() string {
	if current, err := user.Current(); err == nil {
		return current.Username
	}
	return os.Getenv("USER")
}
