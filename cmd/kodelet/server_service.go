package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/template"
	"time"

	"github.com/jingkaihe/kodelet/pkg/presenter"
	"github.com/pkg/errors"
)

// localServerService runs `kodelet serve --service` under the user's service
// manager, which starts the server at login and restarts it after a crash. A
// clean exit, such as `kodelet server stop`, leaves it stopped until a client
// starts it again.
type localServerService interface {
	Describe() string
	DefinitionPath() string
	// Install writes and loads the definition, which starts the server.
	Install(ctx context.Context, spec localServerServiceSpec) (advice []string, err error)
	Uninstall(ctx context.Context) error
	Start(ctx context.Context) error
}

// localServerServiceSpec holds only the settings that locate the server's
// state and configuration; the server reads PATH and credentials from the
// login shell when it starts.
type localServerServiceSpec struct {
	Command []string
	Env     map[string]string
	LogPath string
}

var newLocalServerService = func() (localServerService, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Wrap(err, "failed to locate the home directory")
	}
	base, err := kodeletBasePath()
	if err != nil {
		return nil, err
	}
	// Each state directory gets its own service, like its own server.
	suffix := ""
	if base != filepath.Join(home, ".kodelet") {
		sum := sha256.Sum256([]byte(base))
		suffix = "-" + hex.EncodeToString(sum[:4])
	}
	switch runtime.GOOS {
	case "darwin":
		label := "dev.kodelet.server" + suffix
		return &launchdService{
			label: label,
			plist: filepath.Join(home, "Library", "LaunchAgents", label+".plist"),
			uid:   os.Getuid(),
		}, nil
	case "linux":
		configHome := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(configHome) {
			configHome = filepath.Join(home, ".config")
		}
		unit := "kodelet-server" + suffix + ".service"
		return &systemdService{unit: unit, path: filepath.Join(configHome, "systemd", "user", unit)}, nil
	default:
		return nil, errors.Errorf("installing the local server as a service is not supported on %s", runtime.GOOS)
	}
}

// installedLocalServerService returns nil when no service definition exists.
func installedLocalServerService() localServerService {
	service, err := newLocalServerService()
	if err != nil {
		return nil
	}
	if _, err := os.Stat(service.DefinitionPath()); err != nil {
		return nil
	}
	return service
}

func localServerServiceSpecFor(directory string) (localServerServiceSpec, error) {
	spec := localServerServiceSpec{Env: map[string]string{}, LogPath: filepath.Join(directory, "server.log")}
	executable, err := stableExecutable()
	if err != nil {
		return spec, err
	}
	spec.Command = []string{executable, "serve", "--service"}
	if os.Getenv("KODELET_BASE_PATH") != "" {
		if spec.Env["KODELET_BASE_PATH"], err = kodeletBasePath(); err != nil {
			return spec, err
		}
	}
	configFile, configMode, err := explicitConfigFile()
	if err != nil {
		return spec, err
	}
	if configFile != "" {
		spec.Env[configFileEnv] = configFile
	}
	if configMode != configFileModeMerge {
		spec.Env[configFileModeEnv] = configMode
	}
	// The service manager provides the account's home directory.
	if current, err := user.Current(); err == nil && os.Getenv("HOME") != "" && os.Getenv("HOME") != current.HomeDir {
		spec.Env["HOME"] = os.Getenv("HOME")
	}
	return spec, nil
}

// stableExecutable prefers the path the user invoked, such as a PATH entry,
// over the file it resolves to, which package managers replace on upgrade.
func stableExecutable() (string, error) {
	invoked := os.Args[0]
	if !strings.Contains(invoked, "/") {
		if path, err := exec.LookPath(invoked); err == nil {
			invoked = path
		}
	}
	if path, err := filepath.Abs(invoked); err == nil && strings.Contains(invoked, "/") {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	path, err := os.Executable()
	return path, errors.Wrap(err, "failed to locate the kodelet executable")
}

func runServiceCommand(ctx context.Context, name string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, name, args...)
	command.Env = os.Environ()
	if runtime.GOOS == "linux" && os.Getenv("XDG_RUNTIME_DIR") == "" {
		// systemctl --user needs it, and shells without a login session lack it.
		command.Env = append(command.Env, "XDG_RUNTIME_DIR=/run/user/"+strconv.Itoa(os.Getuid()))
	}
	output, err := command.CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, errors.Errorf("%s %s: %s", name, strings.Join(args, " "), text)
	}
	return text, nil
}

func writeServiceDefinition(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return errors.Wrapf(err, "failed to create %s", filepath.Dir(path))
	}
	temporary := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	if err := os.WriteFile(temporary, data, 0o644); err != nil {
		return errors.Wrapf(err, "failed to write %s", path)
	}
	return errors.Wrapf(os.Rename(temporary, path), "failed to write %s", path)
}

type launchdService struct {
	label, plist string
	uid          int
}

func (s *launchdService) Describe() string       { return "launchd agent " + s.label }
func (s *launchdService) DefinitionPath() string { return s.plist }
func (s *launchdService) domain() string         { return "gui/" + strconv.Itoa(s.uid) }
func (s *launchdService) target() string         { return s.domain() + "/" + s.label }

func (s *launchdService) loaded(ctx context.Context) bool {
	_, err := runServiceCommand(ctx, "launchctl", "print", s.target())
	return err == nil
}

func (s *launchdService) Install(ctx context.Context, spec localServerServiceSpec) ([]string, error) {
	var plist bytes.Buffer
	if err := launchdPlist.Execute(&plist, struct {
		Label string
		Spec  localServerServiceSpec
	}{s.label, spec}); err != nil {
		return nil, errors.Wrap(err, "failed to render the launchd agent")
	}
	if err := writeServiceDefinition(s.plist, plist.Bytes()); err != nil {
		return nil, err
	}
	// launchd reads the plist only when it loads the agent.
	if err := s.unload(ctx); err != nil {
		return nil, err
	}
	_, _ = runServiceCommand(ctx, "launchctl", "enable", s.target())
	_, err := runServiceCommand(ctx, "launchctl", "bootstrap", s.domain(), s.plist)
	return nil, err
}

func (s *launchdService) Uninstall(ctx context.Context) error {
	if err := s.unload(ctx); err != nil {
		return err
	}
	if err := os.Remove(s.plist); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "failed to remove %s", s.plist)
	}
	return nil
}

func (s *launchdService) Start(ctx context.Context) error {
	if s.loaded(ctx) {
		_, err := runServiceCommand(ctx, "launchctl", "kickstart", s.target())
		return err
	}
	_, err := runServiceCommand(ctx, "launchctl", "bootstrap", s.domain(), s.plist)
	return err
}

// unload waits until launchd forgets the agent, because bootstrapping one
// that is still unloading fails.
func (s *launchdService) unload(ctx context.Context) error {
	if !s.loaded(ctx) {
		return nil
	}
	if _, err := runServiceCommand(ctx, "launchctl", "bootout", s.target()); err != nil && s.loaded(ctx) {
		return err
	}
	for deadline := time.Now().Add(15 * time.Second); s.loaded(ctx); {
		if time.Now().After(deadline) {
			return errors.Errorf("launchd did not unload %s", s.label)
		}
		if err := waitLocalServerPoll(ctx); err != nil {
			return err
		}
	}
	return nil
}

type systemdService struct {
	unit, path string
}

func (s *systemdService) Describe() string       { return "systemd user service " + s.unit }
func (s *systemdService) DefinitionPath() string { return s.path }

func (s *systemdService) systemctl(ctx context.Context, args ...string) (string, error) {
	return runServiceCommand(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

func (s *systemdService) Install(ctx context.Context, spec localServerServiceSpec) ([]string, error) {
	if _, err := s.systemctl(ctx, "show-environment"); err != nil {
		return nil, errors.Wrap(err, "systemd user services are not available")
	}
	var unit bytes.Buffer
	if err := systemdUnit.Execute(&unit, spec); err != nil {
		return nil, errors.Wrap(err, "failed to render the systemd unit")
	}
	if err := writeServiceDefinition(s.path, unit.Bytes()); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", s.unit}, {"restart", s.unit}} {
		if _, err := s.systemctl(ctx, args...); err != nil {
			return nil, err
		}
	}
	if current, err := user.Current(); err == nil {
		linger, err := runServiceCommand(ctx, "loginctl", "show-user", current.Username, "--property=Linger", "--value")
		if err == nil && linger == "no" {
			return []string{fmt.Sprintf("Lingering is off, so the server stops when %[1]s logs out. To start it at boot instead, run: sudo loginctl enable-linger %[1]s", current.Username)}, nil
		}
	}
	return nil, nil
}

func (s *systemdService) Uninstall(ctx context.Context) error {
	if _, err := s.systemctl(ctx, "disable", "--now", s.unit); err != nil {
		return err
	}
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(err, "failed to remove %s", s.path)
	}
	_, err := s.systemctl(ctx, "daemon-reload")
	return err
}

func (s *systemdService) Start(ctx context.Context) error {
	_, err := s.systemctl(ctx, "start", s.unit)
	return err
}

// Both definitions restart the server after a crash, but not after a clean
// exit such as `kodelet server stop`.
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
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>StandardOutPath</key>
  <string>{{xml .Spec.LogPath}}</string>
  <key>StandardErrorPath</key>
  <string>{{xml .Spec.LogPath}}</string>
</dict>
</plist>
`))

var systemdUnit = template.Must(template.New("unit").Funcs(template.FuncMap{
	"arg":   func(s string) string { return systemdQuote(s, true) },
	"value": func(s string) string { return systemdQuote(s, false) },
	"path":  func(s string) string { return strings.ReplaceAll(s, "%", "%%") },
}).Parse(`[Unit]
Description=Kodelet server
Documentation=https://github.com/jingkaihe/kodelet/blob/main/docs/MANUAL.md#local-background-server

[Service]
Type=simple
ExecStart={{range $i, $arg := .Command}}{{if $i}} {{end}}{{arg $arg}}{{end}}
{{- range $name, $value := .Env}}
Environment={{value (printf "%s=%s" $name $value)}}
{{- end}}
Restart=on-failure
RestartSec=5
StandardOutput=append:{{path .LogPath}}
StandardError=append:{{path .LogPath}}

[Install]
WantedBy=default.target
`))

func xmlText(s string) (string, error) {
	var b bytes.Buffer
	err := xml.EscapeText(&b, []byte(s))
	return b.String(), err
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

// execLocalServerService replaces itself with the managed server running in
// the login shell's environment, as if started from a terminal, instead of
// the service manager's minimal one, which lacks PATH entries and credentials.
func execLocalServerService(ctx context.Context) error {
	executable, err := os.Executable()
	if err != nil {
		return errors.Wrap(err, "failed to locate the kodelet executable")
	}
	environment := os.Environ()
	shell, login, err := readLoginShellEnvironment(ctx)
	if err != nil {
		presenter.Warning(fmt.Sprintf("Using the service manager's environment: %v", err))
	} else {
		environment = mergeLoginShellEnvironment(environment, login)
		presenter.Info(fmt.Sprintf("Using the environment of login shell %s", shell))
	}
	return errors.Wrap(syscall.Exec(executable, []string{executable, "serve", "--managed"}, environment), "failed to start the server")
}

// Shell session variables describe the shell that printed the environment,
// and the service definition's variables locate this server's state.
var (
	loginShellSessionVars = []string{"PWD", "OLDPWD", "SHLVL", "_", "TERM", "COLUMNS", "LINES", "TMUX", "TMUX_PANE", "STY", "WINDOW"}
	serviceDefinitionVars = []string{"HOME", "KODELET_BASE_PATH", configFileEnv, configFileModeEnv}
)

func mergeLoginShellEnvironment(environment []string, login map[string]string) []string {
	merged := map[string]string{}
	for _, entry := range environment {
		if name, value, ok := strings.Cut(entry, "="); ok {
			merged[name] = value
		}
	}
	for name, value := range login {
		_, pinned := merged[name]
		if slices.Contains(loginShellSessionVars, name) || (pinned && slices.Contains(serviceDefinitionVars, name)) {
			continue
		}
		merged[name] = value
	}
	result := make([]string, 0, len(merged))
	for _, name := range slices.Sorted(maps.Keys(merged)) {
		result = append(result, name+"="+merged[name])
	}
	return result
}

// readLoginShellEnvironment runs the user's shell as a terminal login would
// and reads the environment it prints between random markers, so rc file
// output cannot corrupt it. Each marker is printed from two halves because
// shells such as dash export $_, the previous command's last argument, so a
// whole marker argument would appear in the printed environment. It stops at
// the closing marker, because processes the rc files start may hold stdout
// open, then kills the shell's process group.
func readLoginShellEnvironment(ctx context.Context) (string, map[string]string, error) {
	shell, err := loginShell()
	if err != nil {
		return "", nil, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return shell, nil, errors.Wrap(err, "failed to generate a marker")
	}
	marker := hex.EncodeToString(random[:])
	half := len(marker) / 2
	printMarker := fmt.Sprintf("printf '%%s%%s' %s %s", marker[:half], marker[half:])
	command := exec.Command(shell, "-l", "-i", "-c", printMarker+"; /usr/bin/env -0; "+printMarker)
	command.Dir, _ = os.UserHomeDir()
	command.Env = append(os.Environ(), "TERM=dumb")
	// With stdin on /dev/null and no controlling terminal, nothing can prompt.
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return shell, nil, err
	}
	if err := command.Start(); err != nil {
		return shell, nil, errors.Wrapf(err, "failed to start %s", shell)
	}
	type result struct {
		vars map[string]string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		vars, err := readMarkedEnvironment(stdout, marker)
		done <- result{vars, err}
	}()
	var read result
	select {
	case read = <-done:
	case <-time.After(10 * time.Second):
		read.err = errors.Errorf("%s did not print its environment within 10s", shell)
	case <-ctx.Done():
		read.err = ctx.Err()
	}
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	_ = command.Wait()
	return shell, read.vars, read.err
}

func readMarkedEnvironment(r io.Reader, marker string) (map[string]string, error) {
	var output []byte
	chunk := make([]byte, 32*1024)
	for {
		n, err := r.Read(chunk)
		output = append(output, chunk[:n]...)
		if _, rest, ok := bytes.Cut(output, []byte(marker)); ok {
			if dump, _, ok := bytes.Cut(rest, []byte(marker)); ok {
				vars := map[string]string{}
				for entry := range bytes.SplitSeq(dump, []byte{0}) {
					if name, value, ok := strings.Cut(string(entry), "="); ok && name != "" {
						vars[name] = value
					}
				}
				return vars, nil
			}
		}
		if err != nil {
			return nil, errors.New("the login shell exited before printing its environment")
		}
		if len(output) > 4<<20 {
			return nil, errors.New("the login shell printed too much output")
		}
	}
}

// loginShell returns $SHELL, or the shell in the user database.
func loginShell() (string, error) {
	if shell := os.Getenv("SHELL"); filepath.IsAbs(shell) {
		return shell, nil
	}
	current, err := user.Current()
	if err != nil {
		return "", errors.Wrap(err, "failed to look up the current user")
	}
	var output []byte
	if runtime.GOOS == "darwin" {
		output, err = exec.Command("dscl", ".", "-read", "/Users/"+current.Username, "UserShell").Output()
	} else {
		output, err = exec.Command("getent", "passwd", current.Username).Output()
	}
	// dscl prints "UserShell: /bin/zsh"; getent ends the passwd entry with it.
	fields := strings.FieldsFunc(string(output), func(r rune) bool { return r == ':' || r == ' ' || r == '\n' })
	if err != nil || len(fields) == 0 || !filepath.IsAbs(fields[len(fields)-1]) {
		return "", errors.Errorf("no login shell found for %s", current.Username)
	}
	return fields[len(fields)-1], nil
}
