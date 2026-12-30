package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet/pkg/binaries"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/osutil"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/jingkaihe/kodelet/pkg/webplugins/trial"
	"github.com/pkg/errors"
)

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
