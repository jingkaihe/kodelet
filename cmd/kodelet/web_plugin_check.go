package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet"
	"github.com/jingkaihe/kodelet/pkg/binaries"
	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/osutil"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/version"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/jingkaihe/kodelet/pkg/webplugins/trial"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newWebPluginCheckCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check <dir>",
		Short: "Try a Web UI plugin on a temporary server, with screenshots",
		Long: `Build a plugin and open it in headless Chrome on a temporary server, without touching your own server or needing its credentials. This runs the plugin's code on this machine, including its local service.

It reports the slots and themes that the plugin added and any errors, and saves screenshots of a new chat, a sample chat, a dark theme and a phone. A plugin with themes is shown in each of them. Look at the screenshots: many mistakes are only visible there.

Use --script to do what a user would. Each script is the body of an async function that runs in the page, on the sample chat, after a fresh load. Browser storage and the plugin's service keep their data between scripts, so a second one can check what the first one saved. What a script returns is printed, and a screenshot is saved when it ends. Scripts can use:

  await click('Send')              click a control by its accessible name, or how that starts
  await type('hello')              fill the message box; pass a field to fill another
  await send('hello')              send a message and wait for the turn to end
  await until(() => value, 5000)   wait for something, up to 5 seconds by default
  controls('Save')                 the visible controls with a name
  await sleep(ms), nameOf(element), and the page's own document and window

A scripted model answers every chat, including the plugin's own. It sends a sample reply, unless the message has "` + trial.UseTools + `" (two commands, one of which fails), "` + trial.ReplySlowly + `" (3 seconds) or "` + trial.Fail + `".

Needs Chrome or Chromium.`,
		Example: `  kodelet web-plugin check ./notes
  kodelet web-plugin check ./notes --script open.js --script after-reload.js --out /tmp/notes`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginCheck,
	}
	cmd.Flags().StringArray("script", nil, "JavaScript file to run on the sample chat (can be repeated)")
	cmd.Flags().String("out", "", "Folder for the screenshots (default: a new temporary folder)")
	cmd.Flags().Int("width", 0, "Page width in pixels (default 1280)")
	cmd.Flags().String("browser-executable", "", "Chrome or Chromium executable (default: browser.executable, then an installed one)")
	return cmd
}

func newWebPluginSourceCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "source [dir]",
		Short: "Write out the guide and source code for building Web UI plugins",
		Long:  `Write the plugin guide, the Web UI's components and styles, the browser and service SDKs and a complete example to a folder. They match this version of Kodelet, unlike what is on GitHub. Prints the folder.`,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var dir string
			if len(args) > 0 {
				dir = args[0]
			} else {
				cache, err := os.UserCacheDir()
				if err != nil {
					return errors.Wrap(err, "failed to locate the cache folder; name a folder instead")
				}
				info := version.Get()
				dir = filepath.Join(cache, "kodelet", "source", info.Version+"-"+info.GitCommit)
				// Local builds of one commit share this folder, so drop files that are gone.
				if err := os.RemoveAll(dir); err != nil {
					return errors.Wrap(err, "failed to clear the source folder")
				}
			}
			dir, err := filepath.Abs(dir)
			if err != nil {
				return err
			}
			if err := webplugins.WriteSource(kodelet.Source, dir); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), dir)
			return nil
		},
	}
}

func runWebPluginCheck(cmd *cobra.Command, args []string) error {
	plugin, err := webplugins.ReadDirectory(args[0])
	if err != nil {
		return err
	}
	if plugin.Manifest.Service != nil && plugin.Manifest.Service.Transport == "http" {
		return errors.New("check can't reach a plugin's HTTP service; try the plugin on a test server instead")
	}
	width, _ := cmd.Flags().GetInt("width")
	if width != 0 && (width < 320 || width > 2560) {
		return errors.New("--width must be between 320 and 2560")
	}
	options := trial.Options{Width: width}
	files, _ := cmd.Flags().GetStringArray("script")
	for _, file := range files {
		code, err := os.ReadFile(file)
		if err != nil {
			return errors.Wrap(err, "failed to read the script")
		}
		options.Scripts = append(options.Scripts, trial.Script{Name: filepath.Base(file), Code: string(code)})
	}
	chrome, _ := cmd.Flags().GetString("browser-executable")
	if chrome == "" {
		chrome = viper.GetString("browser.executable")
	}
	if chrome == "" {
		found, ok := browser.FindExecutable()
		if !ok {
			return errors.New("Chrome was not found; install it or pass --browser-executable")
		}
		chrome = found
	}
	if options.Dir, _ = cmd.Flags().GetString("out"); options.Dir == "" {
		options.Dir, err = os.MkdirTemp("", "kodelet-"+plugin.Manifest.Name+"-")
	} else {
		err = os.MkdirAll(options.Dir, 0o700)
	}
	if err == nil {
		options.Dir, err = filepath.Abs(options.Dir)
	}
	if err != nil {
		return errors.Wrap(err, "failed to create the screenshot folder")
	}

	// The temporary server and Chrome run in their own process groups, which Ctrl+C doesn't reach.
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := prepareWebPlugins(cmd, []*webplugins.Package{plugin}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, trial.Timeout)
	defer cancel()
	server, err := startTrialServer(ctx, plugin.Manifest)
	if err != nil {
		return err
	}
	defer server.stop()
	if options.Chat, err = server.addSamples(ctx, plugin); err != nil {
		return err
	}
	options.URL, options.SignInURL = server.connection.URL, serveURLWithToken(server.connection.URL, server.token)
	options.Browser = browser.NewManager(ctx, browser.Config{Executable: chrome})
	defer options.Browser.Close()
	options.Bundle = plugin.Bundle
	report, err := trial.Run(ctx, options)
	if err != nil {
		return errors.Wrap(err, "could not try the plugin")
	}
	printTrialReport(cmd, plugin.Manifest.Name, report)
	if report.Failed() {
		return errors.Errorf("%s has errors", plugin.Manifest.Name)
	}
	return nil
}

func printTrialReport(cmd *cobra.Command, name string, report trial.Report) {
	out := cmd.OutOrStdout()
	list := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(out, "\n%s:\n", title)
		for _, item := range items {
			fmt.Fprintln(out, "  "+strings.ReplaceAll(item, "\n", "\n  "))
		}
	}
	if report.Error != "" {
		list("Failed", []string{report.Error})
	} else {
		fmt.Fprintf(out, "\n%s loaded.\n", name)
		added := []string{"slots: " + orNone(report.Slots), "themes: " + orNone(report.Themes)}
		fmt.Fprintf(out, "  Added %s\n", strings.Join(added, "; "))
	}
	failure, _, _ := strings.Cut(report.Error, "\n")
	list("Other errors in the console", slices.DeleteFunc(report.Console, func(message string) bool {
		return failure != "" && strings.Contains(message, failure)
	}))
	list("Layout problems", report.Problems)
	for _, script := range report.Scripts {
		if script.Error != "" {
			list(script.Name+" stopped", []string{script.Error})
		} else if script.Result != "" {
			list(script.Name+" returned", []string{script.Result})
		} else {
			fmt.Fprintf(out, "\n%s finished.\n", script.Name)
		}
	}
	list("Now look at these. Text that is too large, clashing colors and bad spacing show up nowhere else", report.Screenshots)
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

// trialServerCommand runs this executable as a server. Tests replace it.
var trialServerCommand = func() (*exec.Cmd, error) {
	executable, err := os.Executable()
	return exec.Command(executable, "serve"), err
}

// trialServer is a server with its own home, state and scripted model.
type trialServer struct {
	root       string
	model      *http.Server
	process    *exec.Cmd
	exited     chan struct{}
	connection localServerConnection
	token      string
}

func startTrialServer(ctx context.Context, manifest webplugins.Manifest) (*trialServer, error) {
	root, err := os.MkdirTemp("", "kodelet-trial-")
	if err != nil {
		return nil, errors.Wrap(err, "failed to create the temporary server")
	}
	s := &trialServer{root: root, exited: make(chan struct{})}
	if err := s.start(ctx, manifest); err != nil {
		s.stop()
		return nil, errors.Wrap(err, "failed to start the temporary server")
	}
	return s, nil
}

func (s *trialServer) start(ctx context.Context, manifest webplugins.Manifest) error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.model = &http.Server{Handler: trial.Model{}, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.model.Serve(listener) }()

	workspace := filepath.Join(s.root, "sample-project")
	for _, dir := range []string{workspace, filepath.Join(s.root, "home"), filepath.Join(s.root, "state")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	}
	// The server would otherwise download ripgrep and fd to its empty home each time.
	binaries.EnsureDepsInstalled(ctx)
	if bin, err := binaries.GetBinDir(); err == nil {
		if err := os.Mkdir(filepath.Join(s.root, "home", ".kodelet"), 0o700); err != nil {
			return err
		}
		if err := os.Symlink(bin, filepath.Join(s.root, "home", ".kodelet", "bin")); err != nil {
			return err
		}
	}
	config, err := json.Marshal(map[string]any{
		"profile": "sample",
		// The scripted model fails only when asked to, so trying again just takes time.
		"retry": map[string]any{"attempts": 1},
		"profiles": map[string]any{"sample": map[string]any{
			"provider": "openai", "model": "gpt-4o", "weak_model": "gpt-4o", "max_tokens": 4096,
			"openai": map[string]any{
				"platform": "openai", "api_mode": "chat_completions",
				"base_url": "http://" + listener.Addr().String() + "/v1", "api_key_env_var": "KODELET_TRIAL_KEY",
			},
		}},
		// The plugin's own chats can attach live extensions. The empty home has no others.
		"extensions": map[string]any{"enabled": true},
		"skills":     map[string]any{"enabled": false},
		"serve": map[string]any{
			"host": "127.0.0.1", "port": 0, "web_auth_mode": "token", "runner_auth_mode": "token",
			"embedded_runner": true, "runner_workspace": workspace,
			"web_plugin_services": map[string]any{"enabled": true},
		},
	})
	if err != nil {
		return err
	}
	configFile := filepath.Join(s.root, "config.yaml") // JSON is also YAML.
	if err := os.WriteFile(configFile, config, 0o600); err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(s.root, "server.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	if s.process, err = trialServerCommand(); err != nil {
		return err
	}
	environment := slices.DeleteFunc(os.Environ(), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return strings.HasPrefix(name, "KODELET_") && name != "KODELET_TEST_CLI_PROCESS" || strings.HasSuffix(name, "_API_KEY")
	})
	s.process.Env = append(environment,
		"HOME="+filepath.Join(s.root, "home"),
		"PATH="+servicePath(ctx, manifest),
		"KODELET_BASE_PATH="+filepath.Join(s.root, "state"),
		"KODELET_CONFIG_FILE="+configFile,
		"KODELET_CONFIG_FILE_MODE=isolated",
		"KODELET_TRIAL_KEY=trial",
	)
	s.process.Dir, s.process.Stdout, s.process.Stderr = workspace, log, log
	osutil.SetProcessGroup(s.process)
	if err := s.process.Start(); err != nil {
		return err
	}
	go func() {
		_ = s.process.Wait()
		close(s.exited)
	}()

	directory := filepath.Join(s.root, "state", "server")
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.exited:
			output, _ := os.ReadFile(log.Name())
			return errors.Errorf("it stopped: %s", output[max(0, len(output)-1000):])
		case <-ticker.C:
		}
		// These fail until the server is ready.
		if s.connection, err = readLocalServerConnection(directory); err != nil {
			continue
		}
		if s.token, err = readLocalServerToken(directory, s.connection); err != nil {
			continue
		}
		if status, err := probeLocalServer(ctx, s.connection, s.token); err == nil && status.APIReady && status.EmbeddedRunner.Ready {
			return nil
		}
	}
}

// servicePath finds the real Node.js behind a version manager's shim, which looks
// for its settings in the home folder that the temporary server doesn't have.
func servicePath(ctx context.Context, manifest webplugins.Manifest) string {
	path := os.Getenv("PATH")
	if manifest.Service == nil || manifest.Service.Command != "node" {
		return path
	}
	node, err := exec.CommandContext(ctx, "node", "-p", "process.execPath").Output()
	if err != nil {
		return path
	}
	return filepath.Dir(strings.TrimSpace(string(node))) + string(os.PathListSeparator) + path
}

type discardChatEvents struct{}

func (discardChatEvents) Send(chat.ChatEvent) error { return nil }

// addSamples installs the plugin and creates two chats, returning the one with
// every kind of content.
func (s *trialServer) addSamples(ctx context.Context, plugin *webplugins.Package) (string, error) {
	client, err := chat.NewClient(s.connection.URL, s.token, "")
	if err != nil {
		return "", err
	}
	plugin.Approve()
	if _, err := client.InstallWebPlugin(ctx, plugin.InstallRequest); err != nil {
		return "", errors.Wrap(err, "could not install the plugin on the temporary server")
	}
	var id string
	for _, message := range []string{"Another chat", "Sample chat (" + trial.UseTools + ")"} {
		id = convtypes.GenerateID()
		if _, err := client.Run(ctx, chat.ChatRequest{ConversationID: id, Message: message}, discardChatEvents{}); err != nil {
			return "", errors.Wrap(err, "could not create a sample chat")
		}
	}
	return id, nil
}

func (s *trialServer) stop() {
	if s.process != nil && s.process.Process != nil {
		_ = s.process.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.exited:
		case <-time.After(5 * time.Second):
		}
		// Also ends what the plugin's service left running.
		_ = osutil.ForceKillProcessGroup(s.process)
	}
	if s.model != nil {
		_ = s.model.Close()
	}
	_ = os.RemoveAll(s.root)
}
