package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/pkg/errors"
)

const launchdUnloadTimeout = 15 * time.Second

// launchdManager runs the daemon as an agent in the user's GUI domain, which
// loads it at login.
type launchdManager struct {
	label        string
	plist        string
	logPath      string
	uid          int
	run          commandRunner
	env          []string
	pollInterval time.Duration
}

func (m *launchdManager) Describe() string {
	return "launchd agent " + m.label
}

func (m *launchdManager) DefinitionPath() string {
	return m.plist
}

func (m *launchdManager) domain() string {
	return fmt.Sprintf("gui/%d", m.uid)
}

func (m *launchdManager) target() string {
	return m.domain() + "/" + m.label
}

func (m *launchdManager) Install(ctx context.Context, spec serviceSpec) ([]string, error) {
	if err := os.MkdirAll(filepath.Dir(m.logPath), 0o700); err != nil {
		return nil, errors.Wrapf(err, "failed to create %s", filepath.Dir(m.logPath))
	}
	plist, err := renderLaunchdPlist(m.label, m.logPath, spec)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(m.plist, []byte(plist), 0o644); err != nil {
		return nil, err
	}
	// launchd reads the plist only when it loads the agent.
	if err := m.unload(ctx); err != nil {
		return nil, err
	}
	_, _ = m.run(ctx, m.env, "launchctl", "enable", m.target())
	if _, err := m.run(ctx, m.env, "launchctl", "bootstrap", m.domain(), m.plist); err != nil {
		return nil, err
	}
	return nil, nil
}

func (m *launchdManager) Uninstall(ctx context.Context) error {
	if err := m.unload(ctx); err != nil {
		return err
	}
	if err := os.Remove(m.plist); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "failed to remove %s", m.plist)
	}
	return nil
}

func (m *launchdManager) Start(ctx context.Context) error {
	return m.load(ctx, "kickstart")
}

// Stop unloads the agent, since KeepAlive would restart a signalled daemon.
// It loads again at the next login.
func (m *launchdManager) Stop(ctx context.Context) error {
	if err := m.requireInstalled(); err != nil {
		return err
	}
	return m.unload(ctx)
}

func (m *launchdManager) Restart(ctx context.Context) error {
	return m.load(ctx, "kickstart", "-k")
}

// load bootstraps an unloaded agent, or runs launchctl with args on a loaded
// one.
func (m *launchdManager) load(ctx context.Context, args ...string) error {
	if err := m.requireInstalled(); err != nil {
		return err
	}
	if m.loaded(ctx) {
		_, err := m.run(ctx, m.env, "launchctl", append(args, m.target())...)
		return err
	}
	_, err := m.run(ctx, m.env, "launchctl", "bootstrap", m.domain(), m.plist)
	return err
}

func (m *launchdManager) Status(ctx context.Context) (serviceStatus, error) {
	status := serviceStatus{State: "not installed"}
	if _, err := os.Stat(m.plist); err == nil {
		status.Installed = true
		status.State = "not loaded"
	}
	out, err := m.run(ctx, m.env, "launchctl", "print", m.target())
	if err != nil {
		return status, nil
	}
	state, pid := parseLaunchctlPrint(out)
	status.State = "loaded"
	if state != "" {
		status.State = "loaded, " + state
	}
	status.Running = state == "running"
	status.PID = pid
	return status, nil
}

func (m *launchdManager) Logs(_ context.Context, w io.Writer) error {
	return tailFile(m.logPath, 64*1024, w)
}

func (m *launchdManager) requireInstalled() error {
	if _, err := os.Stat(m.plist); err != nil {
		return errors.Errorf("the schedule daemon is not installed; run `kodelet-extension-schedule daemon install`")
	}
	return nil
}

func (m *launchdManager) loaded(ctx context.Context) bool {
	_, err := m.run(ctx, m.env, "launchctl", "print", m.target())
	return err == nil
}

// unload waits until launchd forgets the agent, because bootstrapping one
// that is still unloading fails.
func (m *launchdManager) unload(ctx context.Context) error {
	if !m.loaded(ctx) {
		return nil
	}
	if _, err := m.run(ctx, m.env, "launchctl", "bootout", m.target()); err != nil && m.loaded(ctx) {
		return err
	}
	interval := m.pollInterval
	if interval == 0 {
		interval = 200 * time.Millisecond
	}
	deadline := time.Now().Add(launchdUnloadTimeout)
	for m.loaded(ctx) {
		if time.Now().After(deadline) {
			return errors.Errorf("launchd did not unload %s within %s", m.label, launchdUnloadTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	return nil
}

func parseLaunchctlPrint(out string) (state string, pid int) {
	for line := range strings.SplitSeq(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if !ok {
			continue
		}
		switch key {
		case "state":
			if state == "" {
				state = value
			}
		case "pid":
			if pid == 0 {
				pid, _ = strconv.Atoi(value)
			}
		}
	}
	return state, pid
}

var launchdPlist = template.Must(template.New("plist").Funcs(template.FuncMap{"xml": xmlText}).Parse(
	`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>{{xml .Label}}</string>
  <key>ProgramArguments</key>
  <array>
{{- range .Spec.Command}}
    <string>{{xml .}}</string>
{{- end}}
  </array>
{{- with .Spec.Env}}
  <key>EnvironmentVariables</key>
  <dict>
{{- range $name, $value := .}}
    <key>{{xml $name}}</key>
    <string>{{xml $value}}</string>
{{- end}}
  </dict>
{{- end}}
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>{{xml .LogPath}}</string>
  <key>StandardErrorPath</key>
  <string>{{xml .LogPath}}</string>
</dict>
</plist>
`))

func renderLaunchdPlist(label, logPath string, spec serviceSpec) (string, error) {
	var b strings.Builder
	err := launchdPlist.Execute(&b, struct {
		Label, LogPath string
		Spec           serviceSpec
	}{label, logPath, spec})
	return b.String(), errors.Wrap(err, "failed to render the launchd agent")
}

func xmlText(s string) (string, error) {
	var b bytes.Buffer
	err := xml.EscapeText(&b, []byte(s))
	return b.String(), err
}
