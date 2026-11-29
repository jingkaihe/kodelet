package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func init() {
	server := &cobra.Command{
		Use: "server", Short: "Manage the local background server",
		Long: "Manage this user's local background server. These commands never operate on a remote --server endpoint. Use 'kodelet serve' for foreground operation.",
	}
	start := &cobra.Command{Use: "start", Short: "Start or reuse the local background server", Args: cobra.NoArgs, RunE: startLocalServerCommand}
	status := &cobra.Command{Use: "status", Short: "Show local server status", Args: cobra.NoArgs, RunE: localServerStatusCommand}
	urlCommand := &cobra.Command{
		Use:   "url",
		Short: "Print the Web UI address for the local server",
		Long:  "Print the local server's Web UI address, including its access token in token mode or its sign-in URL in OIDC mode. Starts the background server when one is not already running.",
		Args:  cobra.NoArgs,
		RunE:  localServerURLCommand,
	}
	urlCommand.Flags().Bool("open", false, "Open the address in a browser instead of printing it")
	urlCommand.Flags().Bool("no-token", false, "Print the address without the access token")
	stop := &cobra.Command{Use: "stop", Short: "Stop the local background server", Args: cobra.NoArgs, RunE: stopLocalServerCommand}
	restart := &cobra.Command{Use: "restart", Short: "Restart the local server to apply configuration changes", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		if err := stopLocalServerCommand(cmd, args); err != nil {
			return err
		}
		return startLocalServerCommand(cmd, args)
	}}
	for _, command := range []*cobra.Command{stop, restart} {
		command.Flags().Bool("force", false, "Cancel active work before stopping the server")
	}
	install := &cobra.Command{
		Use:   "install",
		Short: "Run the local server as a launchd or systemd user service",
		Long:  "Run the local server as a launchd agent (macOS) or systemd user service (Linux), which starts it at login and restarts it after a crash. The server runs with your login shell's environment. Rerun to update the service after moving the kodelet executable or changing KODELET_BASE_PATH or KODELET_CONFIG_FILE.",
		Args:  cobra.NoArgs,
		RunE:  installLocalServerCommand,
	}
	uninstall := &cobra.Command{Use: "uninstall", Short: "Stop the local server and remove its service", Args: cobra.NoArgs, RunE: uninstallLocalServerCommand}
	for _, command := range []*cobra.Command{install, uninstall} {
		command.Flags().Bool("force", false, "Cancel active work before stopping the server")
	}
	logs := &cobra.Command{Use: "logs", Short: "Show recent background server logs", Args: cobra.NoArgs, RunE: localServerLogsCommand}
	server.AddCommand(start, status, urlCommand, stop, restart, install, uninstall, logs)
	rootCmd.AddCommand(server)
}

func startLocalServerCommand(cmd *cobra.Command, _ []string) error {
	connection, err := ensureLocalServer(cmd.Context(), cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Local server ready at %s (PID %d)\n", connection.URL, connection.PID)
	return nil
}

func localServerStatusCommand(cmd *cobra.Command, _ []string) error {
	directory, err := localServerDirectory()
	if err != nil {
		return err
	}
	if service := installedLocalServerService(); service != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "Service: %s (%s)\n", service.Describe(), service.DefinitionPath())
	}
	connection, err := readLocalServerConnection(directory)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(cmd.OutOrStdout(), "No local server connection is available. Run 'kodelet chat' or 'kodelet server start'.")
		return nil
	}
	if err != nil {
		return err
	}
	token, err := readLocalServerToken(directory, connection)
	if err != nil {
		return err
	}
	status, err := probeLocalServer(cmd.Context(), connection, token)
	if err != nil {
		return err
	}
	log := filepath.Join(directory, "server.log")
	if !connection.Managed {
		log = "printed by 'kodelet serve', not saved to a file"
	}
	output := cmd.OutOrStdout()
	fmt.Fprintf(output, "Server: %s\nPID: %d\nVersion: %s\nManaged: %t\n", connection.URL, connection.PID, status.Version, connection.Managed)
	if connection.AuthDisabled {
		fmt.Fprintln(output, "Authentication: off")
	}
	fmt.Fprintf(output, "API ready: %t\nRunner ready: %t\nActive runs: %d\nLog: %s\n", status.APIReady, status.EmbeddedRunner.Ready, status.ActiveRuns, log)
	if status.EmbeddedRunner.Error != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "Runner error: %s\n", status.EmbeddedRunner.Error)
	}
	return nil
}

func localServerLogsCommand(cmd *cobra.Command, _ []string) error {
	directory, err := localServerDirectory()
	if err != nil {
		return err
	}
	path := filepath.Join(directory, "server.log")
	// Any server.log here is from an earlier background server.
	if connection, err := readLocalServerConnection(directory); err == nil && !connection.Managed && syscall.Kill(connection.PID, 0) == nil {
		return errors.Errorf("the local server runs in the foreground ('kodelet serve', PID %d) and prints its logs there instead of saving them to %s", connection.PID, path)
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return errors.Errorf("no server log yet; the background server writes %s once it starts", path)
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > 64*1024 {
		if _, err := file.Seek(-64*1024, io.SeekEnd); err != nil {
			return err
		}
	}
	_, err = io.Copy(cmd.OutOrStdout(), file)
	return err
}

var localServerOpenBrowser = func(url string) (bool, error) {
	return osutil.OpenBrowserWithin(url, localServerBrowserGrace)
}

const localServerBrowserGrace = 3 * time.Second

// discoverLocalServer reuses any reachable server, including one without an
// embedded runner, and otherwise falls back to managed startup.
func discoverLocalServer(ctx context.Context, output io.Writer) (localServerConnection, string, error) {
	directory, err := localServerDirectory()
	if err != nil {
		return localServerConnection{}, "", err
	}
	if connection, err := readLocalServerConnection(directory); err == nil {
		if token, err := readLocalServerToken(directory, connection); err == nil {
			status, probeErr := probeLocalServer(ctx, connection, token)
			if probeErr == nil && status.APIReady {
				return connection, token, nil
			}
		}
	}
	connection, err := ensureLocalServer(ctx, output)
	if err != nil {
		return localServerConnection{}, "", err
	}
	token, err := readLocalServerToken(directory, connection)
	if err != nil {
		return connection, "", errors.Wrap(err, "failed to read the local server access token")
	}
	return connection, token, nil
}

func localServerURLCommand(cmd *cobra.Command, _ []string) error {
	open, _ := cmd.Flags().GetBool("open")
	noToken, _ := cmd.Flags().GetBool("no-token")
	connection, token, err := discoverLocalServer(cmd.Context(), cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	displayURL := connection.URL
	if connection.WebURL != "" {
		displayURL = connection.WebURL
	}
	target := displayURL
	if connection.WebURL == "" && !noToken && token != "" {
		target = serveURLWithToken(connection.URL, token)
	}
	if !open {
		fmt.Fprintln(cmd.OutOrStdout(), target)
		return nil
	}
	confirmed, err := localServerOpenBrowser(target)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "Could not open the browser automatically: %v\n", err)
	}
	if !confirmed {
		fmt.Fprintln(cmd.OutOrStdout(), target)
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Opened %s\n", displayURL)
	return nil
}

func stopLocalServerCommand(cmd *cobra.Command, _ []string) error {
	force, _ := cmd.Flags().GetBool("force")
	return stopLocalServer(cmd.Context(), cmd.OutOrStdout(), force)
}

func installLocalServerCommand(cmd *cobra.Command, _ []string) error {
	service, err := newLocalServerService()
	if err != nil {
		return err
	}
	directory, err := localServerDirectory()
	if err != nil {
		return err
	}
	spec, err := localServerServiceSpecFor(directory)
	if err != nil {
		return err
	}
	// The service's server cannot start while another one owns the state.
	force, _ := cmd.Flags().GetBool("force")
	if err := stopLocalServer(cmd.Context(), cmd.OutOrStdout(), force); err != nil {
		return err
	}
	if err := osutil.EnsurePrivateDir(directory); err != nil {
		return err
	}
	advice, err := service.Install(cmd.Context(), spec)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Installed %s at %s\n", service.Describe(), service.DefinitionPath())
	if err := startLocalServerCommand(cmd, nil); err != nil {
		return err
	}
	for _, line := range advice {
		fmt.Fprintln(cmd.OutOrStdout(), line)
	}
	return nil
}

func uninstallLocalServerCommand(cmd *cobra.Command, _ []string) error {
	service := installedLocalServerService()
	if service == nil {
		fmt.Fprintln(cmd.OutOrStdout(), "The local server service is not installed.")
		return nil
	}
	force, _ := cmd.Flags().GetBool("force")
	if err := stopLocalServer(cmd.Context(), cmd.OutOrStdout(), force); err != nil {
		return err
	}
	if err := service.Uninstall(cmd.Context()); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Removed %s\n", service.Describe())
	return nil
}

func stopLocalServer(ctx context.Context, output io.Writer, force bool) error {
	ctx, cancel := context.WithTimeout(ctx, localServerTimeout)
	defer cancel()
	directory, err := localServerDirectory()
	if err != nil {
		return err
	}
	startup, err := waitLocalServerLock(ctx, directory)
	if err != nil {
		return err
	}
	defer startup.Close()
	lock, err := tryLocalServerLock(directory, "server.lock")
	if err != nil {
		return err
	}
	if lock != nil {
		_ = lock.Close()
		fmt.Fprintln(output, "Local server is not running.")
		return nil
	}
	connection, err := readLocalServerConnection(directory)
	if err != nil {
		return errors.Wrap(err, "server connection is unavailable; stop the foreground server with its process supervisor or Ctrl+C")
	}
	if !connection.Managed {
		return errors.Errorf("'kodelet server' commands do not stop a server started with 'kodelet serve'; %s", localServerStopAdvice(connection))
	}
	token, err := readLocalServerToken(directory, connection)
	if err != nil {
		return err
	}
	if _, err := probeLocalServer(ctx, connection, token); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"instanceId": connection.InstanceID, "force": force})
	if err != nil {
		return err
	}
	response, err := localServerRequest(ctx, connection, token, http.MethodPost, "/api/server/stop", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return errors.Errorf("could not stop local server (HTTP %d): %s", response.StatusCode, body)
	}
	for {
		lock, err := tryLocalServerLock(directory, "server.lock")
		if err != nil {
			return err
		}
		if lock != nil {
			_ = lock.Close()
			fmt.Fprintln(output, "Local server stopped.")
			return nil
		}
		if err := waitLocalServerPoll(ctx); err != nil {
			return errors.Wrap(err, "server is still stopping; inspect 'kodelet server status' before retrying")
		}
	}
}
