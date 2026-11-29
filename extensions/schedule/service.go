package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

// serviceSpec is the command the service manager runs. Env holds only the
// settings that choose the database and config files, never PATH or
// credentials, which the daemon reads from the login shell.
type serviceSpec struct {
	Executable string
	Args       []string
	Env        map[string]string
}

func (s serviceSpec) Command() []string {
	return append([]string{s.Executable}, s.Args...)
}

type serviceStatus struct {
	Installed bool
	Running   bool
	State     string
	PID       int
}

type serviceManager interface {
	Describe() string
	DefinitionPath() string
	// Install writes the definition, enables it, and (re)starts the daemon.
	// It returns advice for the user.
	Install(ctx context.Context, spec serviceSpec) ([]string, error)
	Uninstall(ctx context.Context) error
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	Status(ctx context.Context) (serviceStatus, error)
	Logs(ctx context.Context, w io.Writer) error
}

type commandRunner func(ctx context.Context, env []string, name string, args ...string) (string, error)

func runCommand(ctx context.Context, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		detail := text
		if detail == "" {
			detail = err.Error()
		}
		return text, errors.Errorf("%s %s: %s", name, strings.Join(args, " "), detail)
	}
	return text, nil
}

func newServiceManager() (serviceManager, error) {
	base, err := basePath()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Wrap(err, "failed to resolve home directory")
	}
	suffix := serviceSuffix(base, home)
	switch runtime.GOOS {
	case "darwin":
		label := "dev.kodelet.schedule" + suffix
		return &launchdManager{
			label:   label,
			plist:   filepath.Join(home, "Library", "LaunchAgents", label+".plist"),
			logPath: filepath.Join(base, "logs", "schedule-daemon.log"),
			uid:     os.Getuid(),
			run:     runCommand,
			env:     os.Environ(),
		}, nil
	case "linux":
		configHome := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(configHome) {
			configHome = filepath.Join(home, ".config")
		}
		unit := "kodelet-schedule" + suffix + ".service"
		return &systemdManager{
			unit: unit,
			path: filepath.Join(configHome, "systemd", "user", unit),
			user: currentUsername(),
			run:  runCommand,
			env:  systemdUserEnv(os.Environ(), os.Getuid()),
		}, nil
	default:
		return nil, errors.Errorf("installing the schedule daemon as a service is not supported on %s; run `kodelet-extension-schedule daemon run` under your own supervisor", runtime.GOOS)
	}
}

// serviceSuffix gives each non-default Kodelet base path its own service.
func serviceSuffix(base, home string) string {
	if filepath.Clean(base) == filepath.Join(home, ".kodelet") {
		return ""
	}
	sum := sha256.Sum256([]byte(filepath.Clean(base)))
	return "-" + hex.EncodeToString(sum[:4])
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
	if strings.Contains(invoked, "/") {
		if path, err := filepath.Abs(invoked); err == nil && checkExecutable(path) == nil {
			return path, nil
		}
	}
	path, err := os.Executable()
	return path, errors.Wrap(err, "failed to locate kodelet-extension-schedule")
}

// serviceSettingsEnv copies the settings the service must share with the
// extension from the environment and the --config and --db flags. Config
// file values are not copied, so later edits to the file still apply.
func serviceSettingsEnv(cmd *cobra.Command) (map[string]string, error) {
	env := map[string]string{}
	set := func(name, value string, absolute bool) error {
		if value = strings.TrimSpace(value); value == "" {
			return nil
		}
		if absolute {
			expanded, err := expandHome(value)
			if err != nil {
				return err
			}
			if value, err = filepath.Abs(expanded); err != nil {
				return errors.Wrapf(err, "failed to resolve %s", name)
			}
		}
		env[name] = value
		return nil
	}
	for _, s := range []struct {
		name     string
		absolute bool
	}{
		{"KODELET_BASE_PATH", true},
		{"KODELET_CONFIG_FILE", true},
		{"KODELET_CONFIG_FILE_MODE", false},
		{"KODELET_SCHEDULE_CONFIG", true},
		{"KODELET_SCHEDULE_DB", false},
	} {
		if err := set(s.name, os.Getenv(s.name), s.absolute); err != nil {
			return nil, err
		}
	}
	flags := cmd.Flags()
	if flags.Changed("config") {
		value, _ := flags.GetString("config")
		if err := set("KODELET_SCHEDULE_CONFIG", value, true); err != nil {
			return nil, err
		}
	}
	if flags.Changed("db") {
		value, _ := flags.GetString("db")
		if err := set("KODELET_SCHEDULE_DB", value, false); err != nil {
			return nil, err
		}
	}
	return env, nil
}

func tailFile(path string, limit int64, w io.Writer) error {
	file, err := os.Open(path)
	if err != nil {
		return errors.Wrapf(err, "no schedule daemon log at %s", path)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > limit {
		if _, err := file.Seek(-limit, io.SeekEnd); err != nil {
			return err
		}
	}
	_, err = io.Copy(w, file)
	return err
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return errors.Wrapf(err, "failed to create %s", filepath.Dir(path))
	}
	tmp := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return errors.Wrapf(err, "failed to write %s", path)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		os.Remove(tmp)
		return errors.Wrapf(err, "failed to write %s", path)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return errors.Wrapf(err, "failed to write %s", path)
	}
	return nil
}
