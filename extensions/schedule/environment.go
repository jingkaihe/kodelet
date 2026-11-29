package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/errors"
	"github.com/spf13/cast"
	"github.com/spf13/viper"
)

const (
	keyLoginShellEnv     = "login_shell_env"
	keyLoginShellEnvVars = "login_shell_env_vars"
	keyEnv               = "env"
)

const (
	// resolvingEnvVar lets rc files skip slow or interactive setup while
	// the daemon reads them.
	resolvingEnvVar = "KODELET_SCHEDULE_RESOLVING_ENV"
	shellEnvTimeout = 10 * time.Second
	maxShellOutput  = 4 << 20
	minEnvRetry     = time.Minute
	maxEnvRetry     = 30 * time.Minute
)

var (
	envNamePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	markerPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	errNoEnvironment = errors.New("no environment printed")
)

var loginShells = map[string]bool{"bash": true, "zsh": true, "fish": true, "sh": true, "dash": true, "ksh": true, "mksh": true}

// sessionVars describe the shell session that printed the environment, not
// the user.
var sessionVars = map[string]bool{
	"PWD": true, "OLDPWD": true, "SHLVL": true, "_": true, "TERM": true,
	"COLUMNS": true, "LINES": true, "TMUX": true, "TMUX_PANE": true, "STY": true, "WINDOW": true,
	resolvingEnvVar: true,
}

// baseVars pass to the login shell as a login would provide them.
var baseVars = []string{
	"USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE",
	"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "SSH_AUTH_SOCK", "__CF_USER_TEXT_ENCODING",
}

type environmentSettings struct {
	LoginShell bool
	// Vars, when set, keeps only these login shell variables.
	Vars []string
	Env  map[string]string
}

func environmentSettingsFrom(v *viper.Viper) (environmentSettings, error) {
	var settings environmentSettings
	var err error
	if settings.LoginShell, err = cast.ToBoolE(v.Get(keyLoginShellEnv)); err != nil {
		return settings, errors.Errorf("invalid %s: %v", keyLoginShellEnv, v.Get(keyLoginShellEnv))
	}
	names, err := stringList(v.Get(keyLoginShellEnvVars))
	if err != nil {
		return settings, errors.Errorf("invalid %s: expected a list of variable names", keyLoginShellEnvVars)
	}
	for _, name := range names {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if !envNamePattern.MatchString(name) {
			return settings, errors.Errorf("invalid %s: %q is not a variable name", keyLoginShellEnvVars, name)
		}
		settings.Vars = append(settings.Vars, name)
	}
	// A list rather than a map, because viper lowercases map keys.
	entries, err := stringList(v.Get(keyEnv))
	if err != nil {
		return settings, errors.Errorf("invalid %s: expected a list of NAME=value entries", keyEnv)
	}
	for _, entry := range entries {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !envNamePattern.MatchString(name) {
			return settings, errors.Errorf("invalid %s entry %q: expected NAME=value", keyEnv, entry)
		}
		if settings.Env == nil {
			settings.Env = map[string]string{}
		}
		settings.Env[name] = value
	}
	return settings, nil
}

func stringList(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	return cast.ToStringSliceE(value)
}

// runEnvironment overlays the daemon's environment for the kodelet processes
// it starts. A local Kodelet server that kodelet acp starts inherits it, and
// so do its runner and every agent tool.
type runEnvironment struct {
	// Vars hold the user's secrets, so they are never logged or stored.
	Vars         map[string]string
	Source       string
	Shell        string
	Elapsed      time.Duration
	Kodelet      string
	KodeletError string
	Warning      string
}

type loginEnvReader func(ctx context.Context) (shell string, vars map[string]string, err error)

func resolveRunEnvironment(ctx context.Context, settings environmentSettings, kodelet string, read loginEnvReader) runEnvironment {
	env := runEnvironment{Vars: map[string]string{}, Source: "task scheduler environment"}
	var warnings []string
	if settings.LoginShell {
		start := time.Now()
		shell, vars, err := read(ctx)
		env.Shell, env.Elapsed = shell, time.Since(start)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf(
				"could not read the login shell environment (%s), so scheduled runs get the task scheduler's own environment, which a service manager keeps minimal",
				err.Error(),
			))
		} else {
			env.Vars = selectLoginVars(vars, settings.Vars)
			env.Source = "login shell " + shell
			if len(settings.Vars) > 0 {
				env.Source += " (" + strings.Join(settings.Vars, ", ") + " only)"
			}
		}
	} else {
		env.Source = "task scheduler environment (login_shell_env is off)"
	}
	if len(settings.Env) > 0 {
		maps.Copy(env.Vars, settings.Env)
		env.Source += fmt.Sprintf(", with %d from the env setting", len(settings.Env))
	}
	path, ok := env.Vars["PATH"]
	if !ok {
		path = os.Getenv("PATH")
	}
	var err error
	if env.Kodelet, err = findExecutable(kodelet, path); err != nil {
		env.KodeletError = err.Error()
		warnings = append(warnings, env.KodeletError)
	}
	env.Warning = strings.Join(warnings, "; ")
	return env
}

func selectLoginVars(vars map[string]string, allowed []string) map[string]string {
	selected := make(map[string]string, len(vars))
	for name, value := range vars {
		if sessionVars[name] || (len(allowed) > 0 && !slices.Contains(allowed, name)) {
			continue
		}
		selected[name] = value
	}
	return selected
}

// findExecutable uses a path as is and looks a name up on path, the PATH
// that kodelet processes get.
func findExecutable(name, path string) (string, error) {
	if name = strings.TrimSpace(name); name == "" {
		name = "kodelet"
	}
	if strings.Contains(name, "/") {
		expanded, err := expandHome(name)
		if err != nil {
			return "", err
		}
		if err := checkExecutable(expanded); err != nil {
			return "", errors.Errorf("kodelet executable %s is not usable (%v); set kodelet in the schedule config", name, err)
		}
		return filepath.Abs(expanded)
	}
	for _, dir := range filepath.SplitList(path) {
		// Relative entries would depend on the working directory.
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		if checkExecutable(candidate) == nil {
			return candidate, nil
		}
	}
	return "", errors.Errorf("kodelet executable %q not found on PATH; set kodelet in the schedule config", name)
}

func checkExecutable(path string) error {
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case info.IsDir():
		return errors.New("is a directory")
	case info.Mode()&0o111 == 0:
		return errors.New("is not executable")
	}
	return nil
}

func readUserLoginEnvironment(ctx context.Context) (string, map[string]string, error) {
	shell, err := loginShell()
	if err != nil {
		return "", nil, err
	}
	if !loginShells[filepath.Base(shell)] {
		return shell, nil, errors.Errorf("%s is not a supported login shell; set login_shell_env to false and use the env setting", shell)
	}
	dump, err := selfDumpCommand()
	if err != nil {
		return shell, nil, err
	}
	vars, err := readShellEnvironment(ctx, shell, dump, shellEnvTimeout)
	return shell, vars, err
}

// loginShell returns $SHELL, or the shell in the user database.
func loginShell() (string, error) {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); filepath.IsAbs(shell) {
		return shell, nil
	}
	current, err := user.Current()
	if err != nil {
		return "", errors.Wrap(err, "failed to look up the current user")
	}
	var out []byte
	if runtime.GOOS == "darwin" {
		out, err = exec.Command("dscl", ".", "-read", "/Users/"+current.Username, "UserShell").Output()
		if err == nil {
			_, shell, _ := strings.Cut(strings.TrimSpace(string(out)), ":")
			out = []byte(shell)
		}
	} else {
		out, err = exec.Command("getent", "passwd", current.Username).Output()
		if err == nil {
			fields := strings.Split(strings.TrimSpace(string(out)), ":")
			out = []byte(fields[len(fields)-1])
		}
	}
	shell := strings.TrimSpace(string(out))
	if err != nil || !filepath.IsAbs(shell) {
		return "", errors.Errorf("no login shell found for %s", current.Username)
	}
	return shell, nil
}

func selfDumpCommand() (func(marker string) string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, errors.Wrap(err, "failed to locate kodelet-extension-schedule")
	}
	// fish treats backslashes in single quotes as escapes.
	if strings.ContainsAny(self, `'\`) {
		return nil, errors.Errorf("cannot pass %s to a shell", self)
	}
	return func(marker string) string {
		return "'" + self + "' daemon dump-env --marker " + marker
	}, nil
}

// readShellEnvironment runs the login shell as a fresh login would and
// returns the environment dump prints between random markers, so rc file
// output cannot corrupt it. It stops reading at the closing marker, because
// processes the rc files start may hold stdout open, then kills the shell's
// process group.
func readShellEnvironment(ctx context.Context, shell string, dump func(marker string) string, timeout time.Duration) (map[string]string, error) {
	marker, err := newMarker()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Wrap(err, "failed to resolve home directory")
	}
	cmd := exec.Command(shell, "-l", "-i", "-c", dump(marker))
	cmd.Dir = home
	cmd.Env = shellBaseEnv(home, shell)
	// With stdin on /dev/null and no controlling terminal, nothing can prompt.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.Wrap(err, "failed to read the login shell")
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.Wrapf(err, "failed to start %s", shell)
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
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var res result
	select {
	case res = <-done:
	case <-timer.C:
		res.err = errors.Errorf("%s timed out after %s", shell, timeout)
	case <-ctx.Done():
		res.err = ctx.Err()
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	waitErr := cmd.Wait()
	if res.err == nil {
		return res.vars, nil
	}
	if errors.Is(res.err, errNoEnvironment) {
		// Never include the output, which may hold secrets.
		if waitErr != nil {
			return nil, errors.Errorf("%s exited before printing its environment: %v", shell, waitErr)
		}
		return nil, errors.Errorf("%s exited before printing its environment", shell)
	}
	return nil, res.err
}

// shellBaseEnv starts the login shell fresh, so the result is the same
// whether a service manager or a terminal starts the daemon.
func shellBaseEnv(home, shell string) []string {
	vars := map[string]string{}
	if runtime.GOOS == "darwin" {
		vars["PATH"] = "/usr/bin:/bin:/usr/sbin:/sbin"
	} else {
		vars["PATH"] = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
		// A login applies /etc/environment through pam_env.
		maps.Copy(vars, readEnvironmentFile("/etc/environment"))
	}
	for _, name := range baseVars {
		if value, ok := os.LookupEnv(name); ok {
			vars[name] = value
		}
	}
	if vars["USER"] == "" {
		if current, err := user.Current(); err == nil {
			vars["USER"], vars["LOGNAME"] = current.Username, current.Username
		}
	}
	vars["HOME"], vars["SHELL"], vars["TERM"] = home, shell, "dumb"
	vars[resolvingEnvVar] = "1"
	env := make([]string, 0, len(vars))
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		env = append(env, name+"="+vars[name])
	}
	return env
}

func readEnvironmentFile(path string) map[string]string {
	vars := map[string]string{}
	file, err := os.Open(path)
	if err != nil {
		return vars
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		name, value, ok := strings.Cut(line, "=")
		if !ok || !envNamePattern.MatchString(name) {
			continue
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		vars[name] = value
	}
	return vars
}

func newMarker() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", errors.Wrap(err, "failed to generate a marker")
	}
	return hex.EncodeToString(buf[:]), nil
}

func readMarkedEnvironment(r io.Reader, marker string) (map[string]string, error) {
	var buf []byte
	chunk := make([]byte, 32<<10)
	for {
		n, err := r.Read(chunk)
		buf = append(buf, chunk[:n]...)
		if vars, ok := parseMarkedEnvironment(buf, marker); ok {
			return vars, nil
		}
		if len(buf) > maxShellOutput {
			return nil, errors.New("the login shell printed too much output")
		}
		if err != nil {
			return nil, errNoEnvironment
		}
	}
}

// parseMarkedEnvironment returns the last JSON object between two markers,
// skipping pairs that are not one, such as an echo of the command.
func parseMarkedEnvironment(output []byte, marker string) (map[string]string, bool) {
	text := string(output)
	var positions []int
	for offset := 0; ; {
		i := strings.Index(text[offset:], marker)
		if i < 0 {
			break
		}
		positions = append(positions, offset+i)
		offset += i + len(marker)
	}
	for i := len(positions) - 2; i >= 0; i-- {
		candidate := text[positions[i]+len(marker) : positions[i+1]]
		if !strings.HasPrefix(candidate, "{") {
			continue
		}
		var vars map[string]string
		if json.Unmarshal([]byte(candidate), &vars) == nil {
			return vars, true
		}
	}
	return nil, false
}

func dumpEnvironment(w io.Writer, marker string) error {
	if !markerPattern.MatchString(marker) {
		return errors.New("invalid marker")
	}
	vars := map[string]string{}
	for _, entry := range os.Environ() {
		if name, value, ok := strings.Cut(entry, "="); ok && name != "" {
			vars[name] = value
		}
	}
	data, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	// A value holding the marker would split the output, so escape it in a
	// form that JSON decoding restores.
	var escaped strings.Builder
	for _, c := range marker {
		fmt.Fprintf(&escaped, `\u%04x`, c)
	}
	_, err = fmt.Fprintf(w, "%s%s%s\n", marker, strings.ReplaceAll(string(data), marker, escaped.String()), marker)
	return err
}

// environmentState is resolved on the daemon's first tick and again, with
// backoff, while it has a warning, so a shell that fails at boot or a kodelet
// installed later is picked up without a restart.
type environmentState struct {
	resolve func(ctx context.Context) runEnvironment
	log     *slog.Logger

	mu       sync.Mutex
	current  runEnvironment
	resolved bool
	retryAt  time.Time
	backoff  time.Duration
}

func newEnvironmentState(resolve func(ctx context.Context) runEnvironment, log *slog.Logger) *environmentState {
	return &environmentState{resolve: resolve, log: log}
}

func (s *environmentState) Current() runEnvironment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

func (s *environmentState) Refresh(ctx context.Context, now time.Time) {
	s.mu.Lock()
	due := !s.resolved || (s.current.Warning != "" && !now.Before(s.retryAt))
	s.mu.Unlock()
	if !due {
		return
	}
	env := s.resolve(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current, s.resolved = env, true
	attrs := []any{"source", env.Source, "kodelet", env.Kodelet, "variables", len(env.Vars), "elapsed", env.Elapsed.Round(time.Millisecond)}
	if env.Warning == "" {
		s.backoff = 0
		s.log.Info("resolved the environment of kodelet processes", attrs...)
		return
	}
	s.backoff = min(max(2*s.backoff, minEnvRetry), maxEnvRetry)
	s.retryAt = now.Add(s.backoff)
	s.log.Warn("the environment of kodelet processes is degraded", append(attrs, "warning", env.Warning, "retryIn", s.backoff)...)
}
