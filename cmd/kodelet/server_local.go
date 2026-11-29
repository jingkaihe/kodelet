package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet/pkg/controlplane"
	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/jingkaihe/kodelet/pkg/runner/controlplaneurl"
	"github.com/jingkaihe/kodelet/pkg/version"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"golang.org/x/sys/unix"
)

const localServerTimeout = 30 * time.Second

type localServerConnection struct {
	SchemaVersion int    `json:"schemaVersion"`
	URL           string `json:"url"`
	WebURL        string `json:"webUrl,omitempty"` // Browser sign-in URL; never append the local API credential.
	PID           int    `json:"pid"`
	InstanceID    string `json:"instanceId"`
	Version       string `json:"version"`
	ConfigFile    string `json:"configFile,omitempty"`
	ConfigMode    string `json:"configMode"`
	Managed       bool   `json:"managed"`
	// AuthDisabled servers publish no client-token; clients send no credential.
	AuthDisabled bool `json:"authDisabled,omitempty"`
}

type localServerStatus struct {
	APIReady       bool                              `json:"apiReady"`
	InstanceID     string                            `json:"instanceId"`
	Version        string                            `json:"version"`
	ActiveRuns     int                               `json:"activeRuns"`
	EmbeddedRunner controlplane.EmbeddedRunnerStatus `json:"embeddedRunner"`
}

func kodeletBasePath() (string, error) {
	base := os.Getenv("KODELET_BASE_PATH")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.Wrap(err, "failed to locate local server state")
		}
		base = filepath.Join(home, ".kodelet")
	}
	return filepath.Abs(base)
}

// localServerDirectory does not create state during explicit remote connections.
func localServerDirectory() (string, error) {
	base, err := kodeletBasePath()
	return filepath.Join(base, "server"), err
}

// tryLocalServerLock returns a nil file when another process owns the lock.
// Never unlink lock files: doing so would allow multiple owners of different inodes.
func tryLocalServerLock(directory, name string) (*os.File, error) {
	if err := osutil.EnsurePrivateDir(directory); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(directory, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, err
	}
	for {
		err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err == nil {
		return file, nil
	}
	_ = file.Close()
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return nil, nil //nolint:nilnil // A held advisory lock is not an error.
	}
	return nil, errors.Wrap(err, "failed to lock local server state")
}

func waitLocalServerLock(ctx context.Context, directory string) (*os.File, error) {
	for {
		file, err := tryLocalServerLock(directory, "startup.lock")
		if err != nil || file != nil {
			return file, err
		}
		if err := waitLocalServerPoll(ctx); err != nil {
			return nil, errors.Wrap(err, "timed out waiting for another server lifecycle command")
		}
	}
}

func waitLocalServerPoll(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(50 * time.Millisecond):
		return nil
	}
}

func readLocalServerConnection(directory string) (localServerConnection, error) {
	var connection localServerConnection
	data, err := os.ReadFile(filepath.Join(directory, "connection.json"))
	if err != nil {
		return connection, err
	}
	if err := json.Unmarshal(data, &connection); err != nil {
		return connection, errors.Wrap(err, "invalid local server connection state")
	}
	parsed, err := url.Parse(connection.URL)
	if err != nil || parsed.Scheme != "http" || !controlplaneurl.IsLoopbackHostname(parsed.Hostname()) || parsed.Port() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" {
		return connection, errors.New("invalid local server endpoint; expected a loopback HTTP address")
	}
	if connection.SchemaVersion != 1 || connection.InstanceID == "" {
		return connection, errors.New("unsupported local server connection state")
	}
	return connection, nil
}

func writeLocalServerFile(directory, name string, data []byte) error {
	file, err := os.CreateTemp(directory, ".server-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(directory, name))
}

func publishLocalServer(directory, endpoint, token, instanceID string, managed bool, webURL string) error {
	configFile, configMode, err := explicitConfigFile()
	if err != nil {
		return err
	}
	connection := localServerConnection{
		SchemaVersion: 1, URL: endpoint, WebURL: webURL, PID: os.Getpid(), InstanceID: instanceID,
		Version: version.Version, ConfigFile: configFile, ConfigMode: configMode, Managed: managed,
		AuthDisabled: token == "",
	}
	data, err := json.MarshalIndent(connection, "", "  ")
	if err != nil {
		return err
	}
	if token != "" {
		if err := writeLocalServerFile(directory, "client-token", []byte(token)); err != nil {
			return err
		}
	}
	return writeLocalServerFile(directory, "connection.json", append(data, '\n'))
}

// readLocalServerToken returns no token for a server with authentication disabled.
func readLocalServerToken(directory string, connection localServerConnection) (string, error) {
	if connection.AuthDisabled {
		return "", nil
	}
	token, err := os.ReadFile(filepath.Join(directory, "client-token"))
	return strings.TrimSpace(string(token)), err
}

func localServerRequest(ctx context.Context, connection localServerConnection, token, method, path string, body io.Reader) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, connection.URL+path, body)
	if err != nil {
		return nil, err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// Local discovery must not send its credential through an HTTP proxy.
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	return client.Do(request)
}

func probeLocalServer(ctx context.Context, connection localServerConnection, token string) (localServerStatus, error) {
	var status localServerStatus
	response, err := localServerRequest(ctx, connection, token, http.MethodGet, "/api/status", nil)
	if err != nil {
		return status, errors.Wrap(err, "could not contact the local server")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return status, errors.Errorf("local server status returned HTTP %d; check authentication and %s", response.StatusCode, localServerLogs(connection))
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&status); err != nil {
		return status, errors.Wrap(err, "invalid local server status response")
	}
	if status.InstanceID != connection.InstanceID {
		return status, errors.New("local server instance does not match connection state; refusing to use a different server")
	}
	return status, nil
}

// localServerLogs says where a server's logs are: a foreground 'kodelet serve'
// prints them instead of writing server.log.
func localServerLogs(connection localServerConnection) string {
	if connection.Managed {
		return "'kodelet server logs'"
	}
	return fmt.Sprintf("the output of 'kodelet serve' (PID %d)", connection.PID)
}

// localServerStopAdvice and localServerRestartAdvice name what works for this
// server: 'kodelet server' commands do not stop a foreground 'kodelet serve'.
func localServerStopAdvice(connection localServerConnection) string {
	if connection.Managed {
		return "stop it with 'kodelet server stop'"
	}
	return fmt.Sprintf("stop 'kodelet serve' (PID %d) with Ctrl+C or its supervisor", connection.PID)
}

func localServerRestartAdvice(connection localServerConnection) string {
	if connection.Managed {
		return "run 'kodelet server restart'"
	}
	return fmt.Sprintf("restart 'kodelet serve' (PID %d)", connection.PID)
}

func describeConfigFile(file, mode string) string {
	description := "the default configuration"
	if file != "" {
		description = file
	}
	if mode == configFileModeIsolate {
		description += " (isolated)"
	}
	return description
}

// localServerHost returns the loopback address reachable through this binding.
// Wildcard listeners retain their configured exposure, but local credentials
// and lifecycle requests always travel over loopback.
func localServerHost(host string) string {
	switch host {
	case "0.0.0.0":
		return "127.0.0.1"
	case "::":
		return "::1"
	default:
		if controlplaneurl.IsLoopbackHostname(host) {
			return host
		}
		return ""
	}
}

// prepareLocalServeConfig preserves the operator's network/auth policy.
// Request-scoped CLI model flags are never forwarded.
func prepareLocalServeConfig(config *ServeConfig) error {
	if localServerHost(config.Host) == "" {
		return errors.New("background startup requires a loopback or wildcard host; use 'kodelet serve' and --server for a specific non-loopback interface")
	}
	webMode, runnerMode, err := resolveServeAuthModes(config)
	if err != nil {
		return err
	}
	if webMode == controlplane.WebAuthModeNone || runnerMode == controlplane.RunnerAuthModeNone {
		return errors.New("background startup requires authentication; use 'kodelet serve' for unauthenticated deployments")
	}
	if !config.EmbeddedRunner && runnerMode == controlplane.RunnerAuthModeToken && config.RunnerAuthToken == "" {
		return errors.New("background startup without an embedded runner requires serve.runner_auth_token or serve.runner_auth_mode: enrollment")
	}
	if config.EmbeddedRunner && config.RunnerWorkspace == "" {
		config.RunnerWorkspace, err = os.UserHomeDir()
		if err != nil {
			return err
		}
	}
	return validateServeConfig(config)
}

var detachedServerCommand = func() (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return exec.Command(executable, "serve", "--managed"), nil
}

// spawnLocalServer also returns the log offset where the child's output begins.
func spawnLocalServer(directory string) (<-chan error, int64, error) {
	command, err := detachedServerCommand()
	if err != nil {
		return nil, 0, err
	}
	log, err := os.OpenFile(filepath.Join(directory, "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, 0, err
	}
	defer log.Close()
	if err := log.Chmod(0o600); err != nil {
		return nil, 0, err
	}
	info, err := log.Stat()
	if err != nil {
		return nil, 0, err
	}
	// No CommandContext: a client cancellation must not kill the shared daemon.
	// Nil stdin becomes /dev/null; neither output stream retains the client pipe.
	command.Stdout, command.Stderr = log, log
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return nil, 0, errors.Wrap(err, "failed to start detached Kodelet server")
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	return done, info.Size(), nil
}

// localServerStartupError returns the error a server printed to its log after
// offset, such as an occupied port, so clients need not inspect the log.
func localServerStartupError(path string, offset int64) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.NewSectionReader(file, offset, 1<<20))
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(data)) {
		if failure, ok := strings.CutPrefix(strings.TrimSpace(line), "Error: "); ok {
			return failure
		}
	}
	return ""
}

func ensureLocalServer(ctx context.Context, output io.Writer) (localServerConnection, error) {
	ctx, cancel := context.WithTimeout(ctx, localServerTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return localServerConnection{}, err
	}
	directory, err := localServerDirectory()
	if err != nil {
		return localServerConnection{}, err
	}
	startup, err := waitLocalServerLock(ctx, directory)
	if err != nil {
		return localServerConnection{}, err
	}
	defer startup.Close()
	lock, err := tryLocalServerLock(directory, "server.lock")
	if err != nil {
		return localServerConnection{}, err
	}
	var childDone <-chan error
	var service localServerService
	var logOffset int64
	log := filepath.Join(directory, "server.log")
	if lock != nil {
		// No owning daemon. Leave stale credentials alone until the old endpoint
		// is confirmed absent; a reachable but unhealthy server is not missing.
		connection, readErr := readLocalServerConnection(directory)
		if readErr == nil {
			token, tokenErr := readLocalServerToken(directory, connection)
			if tokenErr != nil {
				_ = lock.Close()
				return connection, tokenErr
			}
			_, probeErr := probeLocalServer(ctx, connection, token)
			if !errors.Is(probeErr, syscall.ECONNREFUSED) {
				_ = lock.Close()
				return connection, errors.New("local server state has no process lock but its endpoint is not confirmed stopped; refusing to start a competing server")
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			_ = lock.Close()
			return connection, readErr
		}
		config := NewServeConfig()
		if err := applyTrustedServeConfig(config); err != nil {
			_ = lock.Close()
			return connection, err
		}
		if err := prepareLocalServeConfig(config); err != nil {
			_ = lock.Close()
			return connection, err
		}
		if err := os.Remove(filepath.Join(directory, "connection.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = lock.Close()
			return connection, err
		}
		_ = lock.Close()
		fmt.Fprintln(output, "Starting local Kodelet server…")
		if service = installedLocalServerService(); service != nil {
			if info, err := os.Stat(log); err == nil {
				logOffset = info.Size()
			}
			if err := service.Start(ctx); err != nil {
				return connection, errors.Wrapf(err, "failed to start the %s", service.Describe())
			}
		} else if childDone, logOffset, err = spawnLocalServer(directory); err != nil {
			return connection, err
		}
	}
	for {
		select {
		case childErr := <-childDone:
			if failure := localServerStartupError(log, logOffset); failure != "" {
				return localServerConnection{}, errors.Errorf("local server exited during startup: %s; see %s", failure, log)
			}
			return localServerConnection{}, errors.Errorf("local server exited during startup (%v); check %s", childErr, log)
		default:
		}
		// The service manager retries a failed server; report its first error.
		if service != nil {
			if failure := localServerStartupError(log, logOffset); failure != "" {
				return localServerConnection{}, errors.Errorf("the %s failed to start: %s; see %s", service.Describe(), failure, log)
			}
		}
		connection, readErr := readLocalServerConnection(directory)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return connection, readErr
		}
		if readErr == nil {
			configFile, configMode, err := explicitConfigFile()
			if err != nil {
				return connection, err
			}
			if configFile != connection.ConfigFile || configMode != connection.ConfigMode {
				return connection, errors.Errorf("the local server uses %s, but this command uses %s; %s, then retry", describeConfigFile(connection.ConfigFile, connection.ConfigMode), describeConfigFile(configFile, configMode), localServerStopAdvice(connection))
			}
			if connection.Version != version.Version {
				return connection, errors.Errorf("the local server runs Kodelet %s, but this command is %s; %s", connection.Version, version.Version, localServerRestartAdvice(connection))
			}
			token, err := readLocalServerToken(directory, connection)
			if err != nil {
				return connection, err
			}
			status, err := probeLocalServer(ctx, connection, token)
			if err != nil && !errors.Is(err, syscall.ECONNREFUSED) {
				return connection, err
			}
			if err == nil {
				if status.EmbeddedRunner.Error != "" {
					return connection, errors.Errorf("local server's embedded runner is unavailable: %s; check %s", status.EmbeddedRunner.Error, localServerLogs(connection))
				}
				if status.APIReady && (!status.EmbeddedRunner.Enabled || status.EmbeddedRunner.Ready) {
					return connection, nil
				}
			}
		}
		if err := waitLocalServerPoll(ctx); err != nil {
			return localServerConnection{}, errors.Wrapf(err, "local server did not become ready; check %s (an existing server may require an explicit --server)", filepath.Join(directory, "server.log"))
		}
	}
}

func prepareClientServer(ctx context.Context, cmd *cobra.Command) (string, string, error) {
	server, configured := serverFlagOrConfig(cmd)
	token, source, err := resolveControlPlaneAuthToken(cmd, server)
	if configured || ((source == controlPlaneAuthTokenSourceStored || err != nil) && !viper.IsSet("serve")) {
		// Explicit endpoints remain connect-only. Without a local serve policy,
		// preserve saved sign-ins to existing operator-managed servers too.
		return server, token, err
	}
	output := cmd.ErrOrStderr()
	if cmd.Name() == "chat" {
		// The TUI renders startup status while the daemon starts in the background.
		output = io.Discard
	}
	connection, err := ensureLocalServer(ctx, output)
	if err != nil {
		return "", "", err
	}
	server = connection.URL
	token, _, err = resolveControlPlaneAuthToken(cmd, server)
	return server, token, err
}
