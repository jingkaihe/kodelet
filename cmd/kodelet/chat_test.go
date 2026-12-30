package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/cmd/internal/localserver"
	chatpkg "github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/controlplane"
	"github.com/jingkaihe/kodelet/pkg/controlplane/userauth"
	"github.com/jingkaihe/kodelet/pkg/messagehistory"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/tui"
	"github.com/jingkaihe/kodelet/pkg/tui/termimage"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetChatConfigFromFlags(t *testing.T) {
	cmd := &cobra.Command{Use: "chat"}
	defaults := NewChatConfig()
	cmd.Flags().StringP("resume", "r", defaults.ResumeConvID, "")
	cmd.Flags().String("cwd", defaults.CWD, "")
	cmd.Flags().String("theme", tui.AutoThemeName, "")
	cmd.Flags().BoolP("follow", "f", defaults.Follow, "")
	cmd.Flags().Bool("no-extensions", defaults.NoExtensions, "")
	cmd.Flags().Bool("no-tools", defaults.NoTools, "")
	cmd.Flags().String("runner", defaults.Runner, "")
	cmd.Flags().String("runner-profile", defaults.RunnerProfile, "")
	cmd.Flags().String("server", defaults.Server, "")
	cmd.Flags().String("auth-token", defaults.AuthToken, "")

	require.NoError(t, cmd.Flags().Set("resume", "conv-1"))
	require.NoError(t, cmd.Flags().Set("cwd", " /tmp/project "))
	require.NoError(t, cmd.Flags().Set("theme", " tokyo-night "))
	require.NoError(t, cmd.Flags().Set("no-extensions", "true"))
	require.NoError(t, cmd.Flags().Set("no-tools", "true"))
	require.NoError(t, cmd.Flags().Set("runner", " runner-1 "))
	require.NoError(t, cmd.Flags().Set("runner-profile", " workspace "))

	config := getChatConfigFromFlags(cmd)

	assert.Equal(t, "conv-1", config.ResumeConvID)
	assert.Equal(t, "/tmp/project", config.CWD)
	assert.Equal(t, "tokyo-night", config.Theme)
	assert.True(t, config.NoExtensions)
	assert.True(t, config.NoTools)
	assert.Equal(t, "runner-1", config.Runner)
	assert.Equal(t, "workspace", config.RunnerProfile)
}

func TestChatWelcomeSettings(t *testing.T) {
	for _, setting := range []struct {
		name, defaultValue, selected string
		parse                        func(string) (string, error)
	}{
		{
			name: "effect", defaultValue: "none", selected: "matrix",
			parse: tui.ParseWelcomeEffect,
		},
		{
			name: "style", defaultValue: tui.DefaultWelcomeStyle, selected: "plain",
			parse: tui.ParseWelcomeStyle,
		},
	} {
		t.Run(setting.name, func(t *testing.T) {
			flagName := "welcome-" + setting.name
			key := "welcome_" + setting.name
			env := "KODELET_WELCOME_" + strings.ToUpper(setting.name)
			flag := chatCmd.Flags().Lookup(flagName)
			require.NotNil(t, flag)
			assert.Empty(t, flag.DefValue, "the flag default must not mask the environment or user configuration")
			selected, fallback := setting.selected, setting.defaultValue
			for _, test := range []struct {
				name, flag, env, configured, want string
			}{
				{name: "default", want: fallback},
				{name: "configuration", configured: strings.ToUpper(selected), want: selected},
				{name: "environment overrides configuration", env: fallback, configured: selected, want: fallback},
				{name: "flag overrides environment and configuration", flag: fallback, env: selected, configured: selected, want: fallback},
				{name: "blank flag falls through", flag: " ", configured: selected, want: selected},
				{name: "blank environment falls through", env: " ", configured: selected, want: selected},
				{name: "flag masks invalid defaults", flag: " " + strings.ToUpper(selected) + " ", env: "invalid", configured: "invalid", want: selected},
				{name: "environment masks invalid configuration", env: " " + strings.ToUpper(selected) + " ", configured: "invalid", want: selected},
			} {
				t.Run(test.name, func(t *testing.T) {
					t.Setenv(env, test.env)
					setTUIConfigForTest(t, key, test.configured)
					var args []string
					if test.flag != "" {
						args = append(args, "--"+flagName+"="+test.flag)
					}
					value, err := resolveTUISetting(daemonChatCommandForTest(t, args...), flagName, setting.parse)
					require.NoError(t, err)
					assert.Equal(t, test.want, value)
				})
			}
		})
	}
}

func TestChatRejectsInvalidWelcomeSettingsBeforeStartup(t *testing.T) {
	for _, name := range []string{"effect", "style"} {
		t.Setenv("KODELET_WELCOME_"+strings.ToUpper(name), "")
		setTUIConfigForTest(t, "welcome_"+name, "")
	}
	var calls atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	t.Cleanup(daemon.Close)
	for _, name := range []string{"effect", "style"} {
		flagName := "welcome-" + name
		key := "welcome_" + name
		env := "KODELET_WELCOME_" + strings.ToUpper(name)
		for _, test := range []struct {
			flag, env, configured, source string
		}{
			{flag: "invalid", source: "--" + flagName},
			{env: "invalid", source: env},
			{configured: "invalid", source: key + " setting"},
		} {
			t.Run(test.source, func(t *testing.T) {
				t.Setenv(env, test.env)
				setTUIConfigForTest(t, key, test.configured)
				cmd := daemonChatCommandForTest(t, "--server="+daemon.URL, "--"+flagName+"="+test.flag)
				err := chatCmd.RunE(cmd, nil)
				require.ErrorContains(t, err, "invalid "+test.source)
				assert.ErrorContains(t, err, `unknown welcome `+name+` "invalid"`)
			})
		}
	}
	assert.Zero(t, calls.Load(), "invalid settings must fail before the TUI starts or contacts the daemon")
}

func TestChatImageProtocolSetting(t *testing.T) {
	flag := chatCmd.Flags().Lookup("image-protocol")
	require.NotNil(t, flag)
	assert.Empty(t, flag.DefValue, "the flag default must not mask the environment or user configuration")
	for _, test := range []struct {
		name, flag, env, configured, want string
	}{
		{name: "default", want: termimage.SettingAuto},
		{name: "configuration", configured: "ITERM2", want: termimage.SettingITerm2},
		{name: "environment overrides configuration", env: "none", configured: "kitty", want: termimage.SettingNone},
		{name: "flag overrides environment", flag: "kitty", env: "none", want: termimage.SettingKitty},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("KODELET_IMAGE_PROTOCOL", test.env)
			setTUIConfigForTest(t, "image_protocol", test.configured)
			var args []string
			if test.flag != "" {
				args = append(args, "--image-protocol="+test.flag)
			}
			value, err := resolveTUISetting(daemonChatCommandForTest(t, args...), "image-protocol", termimage.ParseSetting)
			require.NoError(t, err)
			assert.Equal(t, test.want, value)
		})
	}

	t.Setenv("KODELET_IMAGE_PROTOCOL", "sixel")
	_, err := resolveTUISetting(daemonChatCommandForTest(t), "image-protocol", termimage.ParseSetting)
	require.ErrorContains(t, err, "invalid KODELET_IMAGE_PROTOCOL")
	assert.ErrorContains(t, err, `unknown image protocol "sixel"`)
}

func setTUIConfigForTest(t *testing.T, key, value string) {
	t.Helper()
	viper.Set(key, value)
	t.Cleanup(func() { viper.Set(key, nil) })
}

func TestGetChatConfigFromFlagsLoadsAuthTokenFromEnvironment(t *testing.T) {
	t.Setenv(controlPlaneAuthTokenEnv, " control-plane-secret ")
	cmd := &cobra.Command{Use: "chat"}
	cmd.Flags().String("auth-token", "", "")

	config := getChatConfigFromFlags(cmd)

	assert.Equal(t, "control-plane-secret", config.AuthToken)
}

func TestGetChatConfigFromFlagsLoadsServerFromConfig(t *testing.T) {
	setServerConfigForTest(t, " https://kodelet.example/control ")
	t.Setenv(controlPlaneServerEnv, "")
	cmd := &cobra.Command{Use: "chat"}
	cmd.Flags().String("server", defaultRunnerServer, "")
	cmd.Flags().String("auth-token", "", "")

	config := getChatConfigFromFlags(cmd)

	assert.Equal(t, "https://kodelet.example/control", config.Server)
	assert.True(t, config.ServerConfigured)
}

func TestChatResumeShortFlag(t *testing.T) {
	cmd := &cobra.Command{Use: "chat"}
	defaults := NewChatConfig()
	cmd.Flags().StringP("resume", "r", defaults.ResumeConvID, "")
	cmd.Flags().String("cwd", defaults.CWD, "")
	cmd.Flags().String("theme", tui.AutoThemeName, "")
	cmd.Flags().BoolP("follow", "f", defaults.Follow, "")
	cmd.Flags().Bool("no-extensions", defaults.NoExtensions, "")
	cmd.Flags().Bool("no-tools", defaults.NoTools, "")

	require.NoError(t, cmd.ParseFlags([]string{"-r", "conv-short"}))

	config := getChatConfigFromFlags(cmd)
	assert.Equal(t, "conv-short", config.ResumeConvID)
}

func TestChatFollowShortFlag(t *testing.T) {
	cmd := &cobra.Command{Use: "chat"}
	defaults := NewChatConfig()
	cmd.Flags().StringP("resume", "r", defaults.ResumeConvID, "")
	cmd.Flags().String("cwd", defaults.CWD, "")
	cmd.Flags().String("theme", tui.AutoThemeName, "")
	cmd.Flags().BoolP("follow", "f", defaults.Follow, "")
	cmd.Flags().Bool("no-extensions", defaults.NoExtensions, "")
	cmd.Flags().Bool("no-tools", defaults.NoTools, "")

	require.NoError(t, cmd.ParseFlags([]string{"-f"}))

	config := getChatConfigFromFlags(cmd)
	assert.True(t, config.Follow)
}

func TestChatNoToolsFlag(t *testing.T) {
	cmd := &cobra.Command{Use: "chat"}
	defaults := NewChatConfig()
	cmd.Flags().StringP("resume", "r", defaults.ResumeConvID, "")
	cmd.Flags().String("cwd", defaults.CWD, "")
	cmd.Flags().String("theme", tui.AutoThemeName, "")
	cmd.Flags().BoolP("follow", "f", defaults.Follow, "")
	cmd.Flags().Bool("no-extensions", defaults.NoExtensions, "")
	cmd.Flags().Bool("no-tools", defaults.NoTools, "")

	require.NoError(t, cmd.Flags().Set("no-tools", "true"))

	config := getChatConfigFromFlags(cmd)
	assert.True(t, config.NoTools)
}

func TestChatRestrictionsBecomeTypedOptions(t *testing.T) {
	cmd := remoteRunCommandForTest()
	require.NoError(t, cmd.ParseFlags([]string{"--no-extensions", "--no-tools=false", "--allowed-tools=", "--max-turns=0", "--auth-token=client"}))
	config := getChatConfigFromFlags(cmd)
	require.NoError(t, config.ConfigError)
	assert.Equal(t, &llmtypes.ExecutionOptions{NoExtensions: new(true), NoTools: new(false), AllowedTools: new([]string{}), MaxTurns: new(0)}, config.Options)
}

func TestPrepareRemoteChatRunnerSelectsAvailableRunner(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "/api/runners", request.URL.Path)
		assert.Equal(t, "Bearer secret", request.Header.Get("Authorization"))
		require.NoError(t, json.NewEncoder(w).Encode(runnerListAPIResponse{Runners: []runnerregistry.Runner{{
			ID:          "runner-1",
			DisplayName: "kodelet-gpu",
			Host:        protocol.Host{Hostname: "worker"},
			Workspace:   protocol.Workspace{Path: "/runner/kodelet", Name: "kodelet"},
			Status:      runnerregistry.RunnerStatusBusy,
			ActiveRunID: "run-1",
			Connected:   true,
		}}}))
	}))
	defer server.Close()

	runner, workspace, err := prepareRemoteChatRunner(t.Context(), &ChatConfig{
		Runner:       "kodelet-gpu",
		Server:       server.URL,
		AuthToken:    "secret",
		ResumeConvID: "conversation-1",
		CWD:          "/runner/other-project",
		NoTools:      true,
		NoExtensions: true,
	})

	require.NoError(t, err)
	assert.NotNil(t, runner)
	assert.Equal(t, "/runner/kodelet", workspace)
}

func TestPrepareServerChatRunner(t *testing.T) {
	setServerConfigForTest(t, "")
	t.Setenv(controlPlaneServerEnv, "")
	cmd := &cobra.Command{Use: "chat"}
	cmd.Flags().String("server", defaultRunnerServer, "")
	cmd.Flags().String("auth-token", "", "")
	config := getChatConfigFromFlags(cmd)
	runner, err := prepareServerChatRunner(config)
	require.NoError(t, err)
	assert.NotNil(t, runner)

	require.NoError(t, cmd.Flags().Set("server", "http://localhost:8080"))
	config = getChatConfigFromFlags(cmd)
	runner, err = prepareServerChatRunner(config)
	require.NoError(t, err)
	assert.NotNil(t, runner)
	runner, err = prepareServerChatRunner(&ChatConfig{Server: defaultRunnerServer, CWD: "/tmp/project"})
	require.NoError(t, err)
	assert.NotNil(t, runner)
	_, err = prepareServerChatRunner(&ChatConfig{Server: defaultRunnerServer, NoTools: true})
	require.NoError(t, err)
}

func TestPrepareRemoteChatSettingsUsesControlPlaneProfiles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		assert.Equal(t, "/api/chat/settings", request.URL.Path)
		profile := request.URL.Query().Get("profile")
		response := chatpkg.ControlPlaneChatSettings{
			CurrentProfile: "work",
			Model:          "work-model",
			ModelOptions:   []string{"work-model", "work-alternative"},
			Profiles: []chatpkg.ControlPlaneProfileOption{
				{Name: "default", Active: true},
				{Name: "work"},
			},
			ReasoningEffort:        "high",
			ReasoningEffortOptions: []string{"medium", "high"},
			DefaultCWD:             "/control-plane/workspace",
		}
		if profile == "default" {
			response.CurrentProfile = "default"
			response.Model = "default-model"
			response.ModelOptions = []string{"default-model", "default-alternative"}
			response.ReasoningEffort = "medium"
			response.ReasoningEffortOptions = []string{"low", "medium"}
		}
		require.NoError(t, json.NewEncoder(w).Encode(response))
	}))
	defer server.Close()
	runner, err := chatpkg.NewClient(server.URL, "", "runner-1")
	require.NoError(t, err)

	profile, options, settings, defaultCWD, err := prepareRemoteChatSettings(t.Context(), runner, chatpkg.WorkspaceTarget{Profile: "work"})
	require.NoError(t, err)
	assert.Equal(t, "work", profile)
	assert.Equal(t, []string{"default", "work"}, options)
	assert.Equal(t, "work-model", settings["work"].Model)
	assert.Equal(t, []string{"work-model", "work-alternative"}, settings["work"].ModelOptions)
	assert.Equal(t, "default-model", settings["default"].Model)
	assert.Equal(t, []string{"default-model", "default-alternative"}, settings["default"].ModelOptions)
	assert.Equal(t, "high", settings["work"].ReasoningEffort)
	assert.Equal(t, []string{"low", "medium"}, settings["default"].ReasoningEffortOptions)
	assert.Equal(t, "/control-plane/workspace", defaultCWD)
	require.NoError(t, validateRemoteReasoningEffort("high", settings["work"].ReasoningEffortOptions))
	require.ErrorContains(t, validateRemoteReasoningEffort("max", settings["work"].ReasoningEffortOptions), "not allowed")
}

func TestPrepareRemoteChatSettingsRequiresResolvedProfile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{
			Profiles: []chatpkg.ControlPlaneProfileOption{{Name: "flair", Active: true}},
		}))
	}))
	t.Cleanup(server.Close)
	runner, err := chatpkg.NewClient(server.URL, "", "runner-1")
	require.NoError(t, err)

	profile, options, settings, _, err := prepareRemoteChatSettings(t.Context(), runner, chatpkg.WorkspaceTarget{})
	require.ErrorContains(t, err, "did not return a model profile")
	assert.Empty(t, profile)
	assert.Empty(t, options)
	assert.Empty(t, settings)
}

func daemonChatCommandForTest(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := remoteRunCommandForTest()
	cmd.Use = "chat"
	cmd.Flags().String("theme", tui.AutoThemeName, "")
	cmd.Flags().String("welcome-effect", "", "")
	cmd.Flags().String("welcome-style", "", "")
	cmd.Flags().String("image-protocol", "", "")
	require.NoError(t, cmd.ParseFlags(append([]string{"--auth-token=client"}, args...)))
	return cmd
}

func TestPrepareDaemonChatUsesConnectedServerURL(t *testing.T) {
	for _, test := range []struct {
		name, prefix string
		local        bool
	}{
		{name: "normalized explicit server with base path", prefix: "/kodelet"},
		{name: "discovered local daemon with assigned port", local: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := localServerTestState(t)
			forbidLocalServerSpawn(t)
			var statusCalls atomic.Int32
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer client", r.Header.Get("Authorization"))
				switch r.URL.Path {
				case test.prefix + "/api/status":
					statusCalls.Add(1)
					require.NoError(t, json.NewEncoder(w).Encode(localserver.Status{
						APIReady:   true,
						InstanceID: "chat",
						EmbeddedRunner: controlplane.EmbeddedRunnerStatus{
							Enabled: true,
							Ready:   true,
						},
					}))
				case test.prefix + "/api/chat/settings":
					require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{
						CurrentProfile:     "flair",
						DefaultRunnerID:    "runner",
						DefaultRunnerReady: true,
					}))
				case test.prefix + "/api/chat/cwd-suggestions":
					require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/workspace"}))
				default:
					http.NotFound(w, r)
				}
			}))
			defer daemon.Close()
			var args []string
			if test.local {
				lock, err := tryLocalServerLock(directory, "server.lock")
				require.NoError(t, err)
				require.NotNil(t, lock)
				defer lock.Close()
				require.NoError(t, publishLocalServer(directory, daemon.URL, "client", "chat", true, ""))
			} else {
				args = []string{"--server=" + daemon.URL + test.prefix + "//./"}
			}
			config, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, args...))
			require.NoError(t, err)
			assert.Equal(t, daemon.URL+test.prefix, config.ServerURL)
			assert.Equal(t, "/workspace", config.CWD)
			if test.local {
				assert.Positive(t, statusCalls.Load(), "chat must connect through local daemon discovery")
			} else {
				assert.Zero(t, statusCalls.Load(), "explicit servers must not use local daemon discovery")
			}
		})
	}
}

func TestCLIClientsRefreshSavedCredentialsAcrossRequests(t *testing.T) {
	for _, command := range []string{"chat", "run", "acp", "runner"} {
		sources := []string{"saved"}
		if command == "chat" {
			// Precedence is shared by all entry points; exercise overrides once.
			sources = append(sources, "flag", "environment")
		}
		for _, source := range sources {
			t.Run(command+"/"+source, func(t *testing.T) {
				localServerTestState(t)
				forbidLocalServerSpawn(t)
				store, err := userauth.NewStore()
				require.NoError(t, err)
				hardExpiry := time.Now().UTC().Add(time.Hour)
				var refreshes atomic.Int32
				token := func(generation int32) string { return controlPlaneAuthTestBearer(byte(0xa0 + generation)) }
				refreshToken := func(generation int32) string {
					return userauth.RefreshTokenPrefix + strings.TrimPrefix(token(generation), userauth.BearerTokenPrefix)
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == userauth.RefreshPath {
						assert.Equal(t, "saved", source, "explicit tokens must never refresh a stored login")
						var request userauth.RefreshRequest
						require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
						assert.Equal(t, refreshToken(refreshes.Load()), request.RefreshToken)
						generation := refreshes.Add(1)
						require.NoError(t, json.NewEncoder(w).Encode(userauth.RefreshResponse{
							CredentialID: "saved-login", BearerToken: token(generation), RefreshToken: refreshToken(generation),
							AccessExpiresAt: time.Now().UTC().Add(10 * time.Minute), ExpiresAt: hardExpiry,
						}))
						return
					}
					wantToken := "static-token"
					if source == "saved" {
						wantToken = token(refreshes.Load())
					}
					assert.Equal(t, "Bearer "+wantToken, r.Header.Get("Authorization"))
					switch r.URL.Path {
					case "/api/runners":
						require.NoError(t, json.NewEncoder(w).Encode(runnerListAPIResponse{Runners: []runnerregistry.Runner{{
							ID: "runner", Connected: true, Status: runnerregistry.RunnerStatusIdle,
							Workspace: protocol.Workspace{Path: "/workspace"},
						}}}))
					case "/api/chat/settings":
						require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{
							CurrentProfile: "default", DefaultRunnerID: "runner", DefaultRunnerReady: true,
						}))
					case "/api/chat/cwd-suggestions":
						require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/workspace"}))
					default:
						t.Errorf("unexpected endpoint: %s", r.URL.Path)
						http.NotFound(w, r)
					}
				}))
				defer server.Close()
				credential := controlPlaneAuthTestCredential(server.URL, "saved-login", token(0), controlPlaneAuthTestPrincipal("user", "user@example.com"), hardExpiry)
				credential.RefreshToken = refreshToken(0)
				credential.AccessExpiresAt = time.Now().UTC().Add(time.Second)
				require.NoError(t, store.SaveCredential(credential))
				cmd := remoteRunCommandForTest()
				cmd.Use = command
				require.NoError(t, cmd.Flags().Set("server", server.URL))
				require.NoError(t, cmd.Flags().Set("runner", "runner"))
				switch source {
				case "flag":
					require.NoError(t, cmd.Flags().Set("auth-token", "static-token"))
				case "environment":
					t.Setenv(controlPlaneAuthTokenEnv, "static-token")
				}
				var client *chatpkg.Client
				var query func() error
				switch command {
				case "chat":
					cmd.Flags().String("theme", tui.AutoThemeName, "")
					config, err := prepareDaemonChat(t.Context(), cmd)
					require.NoError(t, err)
					client = config.Runner.(*configuredChatRunner).Client
				case "run":
					serverURL, bearer, err := prepareClientServer(t.Context(), cmd)
					require.NoError(t, err)
					client, err = prepareOneShotRunner(t.Context(), cmd, serverURL, bearer, &chatpkg.ChatRequest{})
					require.NoError(t, err)
				case "acp":
					cmd.Flags().String("runner-auth-token", "", "")
					config, err := remoteACPSessionConfig(t.Context(), cmd, server.URL)
					require.NoError(t, err)
					remote, _, err := config.Provider.WaitForRemoteChat(t.Context())
					require.NoError(t, err)
					client = remote.(*chatpkg.Client)
				case "runner":
					cmd.Flags().Bool("json", true, "")
					config := runnerQueryConfigFromFlags(cmd)
					require.NoError(t, config.ConfigError)
					query = func() error { return runRunnerList(t.Context(), config, io.Discard) }
					require.NoError(t, query())
				}
				if client != nil {
					query = func() error {
						_, err := client.ChatSettings(t.Context(), "")
						return err
					}
				}
				if source == "saved" {
					assert.EqualValues(t, 1, refreshes.Load(), "setup should proactively refresh")
				}
				// Simulate time passing without sleeping or replacing the live CLI client.
				credential, found, err := store.LoadCredential(server.URL)
				require.NoError(t, err)
				require.True(t, found)
				credential.AccessExpiresAt = time.Now().UTC().Add(-time.Second)
				require.NoError(t, store.SaveCredential(credential))
				require.NoError(t, query())
				require.NoError(t, query())
				if source == "saved" {
					assert.EqualValues(t, 2, refreshes.Load(), "reuse the refreshed token until it approaches expiry")
				} else {
					assert.Zero(t, refreshes.Load(), "static credentials must not read or refresh the saved login")
				}
			})
		}
	}
}

func TestPrepareDaemonChatPersistentReasoningOverrides(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/chat/settings":
			require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{
				CurrentProfile: "work", DefaultRunnerID: "runner", DefaultRunnerReady: true,
				Model: "gpt-6.2-astra", ModelOptions: []string{"gpt-6.2-astra", "gpt-6.3-astra"},
				ReasoningEffort: "high", ReasoningEffortOptions: []string{"high"},
				ModelReasoningEfforts: map[string][]string{"gpt-6.3-astra": {"high", "persistent"}},
			}))
		case "/api/chat/cwd-suggestions":
			require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/runner"}))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(daemon.Close)
	cmd := daemonChatCommandForTest(t, "--server="+daemon.URL, "--model=gpt-6.3-astra", "--reasoning-effort=persistent")
	config, err := prepareDaemonChat(t.Context(), cmd)
	require.NoError(t, err)
	assert.Equal(t, "persistent", config.ReasoningEffort)
	assert.Equal(t, []string{"high", "persistent"}, config.ReasoningEffortOptions)
	cmd = daemonChatCommandForTest(t, "--server="+daemon.URL, "--model=gpt-6.2-astra", "--reasoning-effort=persistent")
	_, err = prepareDaemonChat(t.Context(), cmd)
	require.ErrorContains(t, err, "not allowed")
}

func TestPrepareDaemonChatUsesRunnerDirectoriesAndTypedRestrictions(t *testing.T) {
	var submissions []chatpkg.ChatRequest
	var discoveries atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer client", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/chat/settings":
			require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{CurrentProfile: "daemon", DefaultRunnerID: "runner", DefaultRunnerReady: true, ReasoningEffort: "medium", ReasoningEffortOptions: []string{"medium"}}))
		case "/api/chat/cwd-suggestions":
			assert.Equal(t, "runner", r.URL.Query().Get("runnerId"))
			assert.Equal(t, "daemon", r.URL.Query().Get("profile"))
			assert.Equal(t, "environment", r.URL.Query().Get("environmentProfile"))
			assert.False(t, r.URL.Query().Has("options"))
			require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/runner-only/selected"}))
		case "/api/chat/slash-commands":
			discoveries.Add(1)
			assert.Equal(t, "runner", r.URL.Query().Get("runnerId"))
			assert.Equal(t, "daemon", r.URL.Query().Get("profile"))
			var options llmtypes.ExecutionOptions
			require.NoError(t, json.Unmarshal([]byte(r.URL.Query().Get("options")), &options))
			assert.Equal(t, new(true), options.NoExtensions)
			assert.Equal(t, new(true), options.NoSkills)
			assert.Nil(t, options.Model)
			require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceDiscoverResult{CWD: "/runner-only/selected", EnvironmentProfile: "environment"}))
		case "/api/chat":
			var request chatpkg.ChatRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			submissions = append(submissions, request)
			w.Header().Set("Content-Type", "application/x-ndjson")
			require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ChatEvent{Kind: "done", ConversationID: request.ConversationID}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	invalidStore := filepath.Join(t.TempDir(), "no-local-state")
	require.NoError(t, os.WriteFile(invalidStore, []byte("not a directory"), 0o600))
	t.Setenv("KODELET_BASE_PATH", invalidStore)
	cmd := daemonChatCommandForTest(t,
		"--server="+daemon.URL,
		"--cwd=~/selected",
		"--runner-profile=environment",
		"--model=central",
		"--no-extensions",
		"--no-skills",
		"--allowed-tools=",
		"--no-tools=false",
		"--max-turns=0",
	)
	config, err := prepareDaemonChat(t.Context(), cmd)
	require.NoError(t, err)
	assert.Implements(t, (*chatpkg.ConversationSource)(nil), config.Runner)
	assert.Equal(t, "/runner-only/selected", config.CWD)
	assert.Equal(t, "daemon", config.Profile)
	assert.Equal(t, "central", config.Model, "the picker starts from the explicit CLI model")
	assert.Equal(t, "environment", config.EnvironmentProfile)
	assert.Empty(t, submissions, "preparing the TUI must not start a provider turn")
	assert.Zero(t, discoveries.Load(), "preparing chat must not initialize extensions for command discovery")
	_, err = config.Runner.Run(t.Context(), chatpkg.ChatRequest{ConversationID: "new", TurnID: "turn", Message: "work", CWD: config.CWD, Profile: config.Profile}, &remoteRunSink{output: io.Discard, diagnostics: io.Discard})
	require.NoError(t, err)
	require.Len(t, submissions, 1)
	assert.Equal(t, "runner", submissions[0].RunnerID)
	assert.Equal(t, "/runner-only/selected", submissions[0].CWD)
	assert.Equal(t, new("central"), submissions[0].Options.Model)
	assert.Equal(t, new(false), submissions[0].Options.NoTools)
	assert.Equal(t, new(0), submissions[0].Options.MaxTurns)
	assert.Equal(t, new([]string{}), submissions[0].Options.AllowedTools)
	assert.EqualValues(t, 1, discoveries.Load())
	_, ok := config.Runner.(chatpkg.ConversationStreamer)
	assert.True(t, ok, "wrapper promotes shared stream and UI transport methods")
}

func TestPrepareDaemonChatResolvesExtensionProfilesInSelectedWorkspace(t *testing.T) {
	for _, explicitRunner := range []bool{false, true} {
		name, runnerID := "default runner", "default-runner"
		if explicitRunner {
			name, runnerID = "explicit runner", "selected-runner"
		}
		t.Run(name, func(t *testing.T) {
			var bootstrapCalls, profileCalls int
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				switch r.URL.Path {
				case "/api/runners":
					require.NoError(t, json.NewEncoder(w).Encode(runnerListAPIResponse{
						Runners: []runnerregistry.Runner{{ID: runnerID, Connected: true, Status: runnerregistry.RunnerStatusIdle}},
					}))
				case "/api/chat/settings":
					if query.Get("bootstrap") == "true" {
						bootstrapCalls++
						require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{
							DefaultRunnerID: "default-runner", DefaultRunnerReady: true,
						}))
						return
					}
					profileCalls++
					assert.Equal(t, runnerID, query.Get("runnerId"))
					assert.Equal(t, "~/selected", query.Get("cwd"))
					assert.Equal(t, "review", query.Get("environmentProfile"))
					assert.JSONEq(t, `{"noSkills":true}`, query.Get("options"))
					profile := query.Get("profile")
					if profile == "" {
						profile = "alpha"
					}
					require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{
						CurrentProfile: profile, Model: profile + "-model",
						Profiles: []chatpkg.ControlPlaneProfileOption{{Name: "alpha", Scope: "extension"}, {Name: "zeta", Scope: "extension"}},
					}))
				case "/api/chat/cwd-suggestions":
					assert.Equal(t, runnerID, query.Get("runnerId"))
					assert.Equal(t, "alpha", query.Get("profile"))
					require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/runner/selected"}))
				default:
					t.Errorf("unexpected endpoint: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(daemon.Close)
			args := []string{"--server=" + daemon.URL, "--cwd=~/selected", "--runner-profile=review", "--no-skills"}
			if explicitRunner {
				args = append(args, "--runner="+runnerID)
			}
			config, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, args...))
			require.NoError(t, err)
			assert.Equal(t, "alpha", config.Profile)
			assert.Equal(t, "alpha-model", config.Model)
			assert.Equal(t, []string{"alpha", "zeta"}, config.ProfileOptions)
			assert.Equal(t, "/runner/selected", config.CWD)
			assert.Equal(t, 2, profileCalls)
			if explicitRunner {
				assert.Zero(t, bootstrapCalls, "an explicit runner never needs the default runner")
			} else {
				assert.Equal(t, 1, bootstrapCalls)
			}
		})
	}
}

func TestPrepareDaemonChatResumeDoesNotRequireCurrentDefaultRunner(t *testing.T) {
	var resolutions atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/conversations/saved":
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"id":                 "saved",
				"cwd":                "/runner-only/saved",
				"runnerId":           "stored",
				"profile":            "removed-profile",
				"model":              "saved-model",
				"environmentProfile": "stored-environment",
				"reasoningEffort":    "high",
			}))
		case "/api/chat/cwd-suggestions":
			resolutions.Add(1)
			assert.Equal(t, "saved", r.URL.Query().Get("conversationId"))
			assert.False(t, r.URL.Query().Has("profile"), "saved discovery must use the server's pinned profile")
			assert.False(t, r.URL.Query().Has("options"))
			require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/runner-only/saved"}))
		case "/api/chat/settings":
			assert.False(t, r.URL.Query().Has("profile"), "optional model choices use the current default, not the removed saved profile")
			http.Error(w, "current default unavailable", http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.Error(w, "current default unavailable", http.StatusServiceUnavailable)
		}
	}))
	defer daemon.Close()
	config, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, "--server="+daemon.URL, "--resume=saved"))
	require.NoError(t, err)
	assert.Equal(t, "removed-profile", config.Profile)
	assert.Equal(t, "saved-model", config.Model)
	assert.Equal(t, "high", config.ReasoningEffort)
	assert.Equal(t, "/runner-only/saved", config.CWD)
	assert.Equal(t, []string{"removed-profile"}, config.ProfileOptions)
	assert.Equal(t, []string{"saved-model"}, config.ModelOptions)
	assert.Nil(t, config.ProfileSettings)
	for _, flags := range [][]string{{"--cwd=/replacement"}, {"--profile=replacement"}, {"--runner-profile="}, {"--reasoning-effort=low"}} {
		_, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, append([]string{"--server=" + daemon.URL, "--resume=saved"}, flags...)...))
		require.Error(t, err)
	}
	assert.EqualValues(t, 1, resolutions.Load(), "resume replacements fail before directory resolution")
}

func TestPrepareDaemonChatResumePreloadsModelChoicesWithoutChangingSavedSettings(t *testing.T) {
	for _, test := range []struct {
		name         string
		savedProfile string
		catalogFails bool
	}{
		{name: "saved profile deleted", savedProfile: "removed-profile"},
		{name: "another profile catalog unavailable", savedProfile: "removed-profile", catalogFails: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var settingsCalls atomic.Int32
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer client", r.Header.Get("Authorization"))
				switch r.URL.Path {
				case "/api/conversations/saved":
					require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
						"id":                 "saved",
						"cwd":                "/runner-only/saved",
						"runnerId":           "stored-runner",
						"profile":            test.savedProfile,
						"model":              "saved-model",
						"environmentProfile": "stored-environment",
						"reasoningEffort":    "high",
					}))
				case "/api/chat/cwd-suggestions":
					assert.Equal(t, "saved", r.URL.Query().Get("conversationId"))
					assert.False(t, r.URL.Query().Has("profile"))
					assert.False(t, r.URL.Query().Has("runnerId"))
					assert.False(t, r.URL.Query().Has("environmentProfile"))
					assert.False(t, r.URL.Query().Has("options"))
					require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/runner-only/saved"}))
				case "/api/chat/settings":
					call := settingsCalls.Add(1)
					profile := r.URL.Query().Get("profile")
					if call == 1 {
						assert.Empty(t, profile, "load choices from the daemon's default rather than the saved profile")
						profile = "live"
					} else {
						assert.Equal(t, "other", profile)
					}
					if test.catalogFails && profile == "other" {
						http.Error(w, "catalog unavailable", http.StatusServiceUnavailable)
						return
					}
					require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{
						CurrentProfile:         profile,
						Profiles:               []chatpkg.ControlPlaneProfileOption{{Name: "live", Active: true}, {Name: "other"}},
						Model:                  profile + "-model",
						ModelOptions:           []string{profile + "-model", profile + "-alternative"},
						ReasoningEffort:        "low",
						ReasoningEffortOptions: []string{"low", "medium"},
						DefaultCWD:             "/different/current/workspace",
						DefaultRunnerID:        "different-runner",
						DefaultRunnerReady:     false,
					}))
				default:
					t.Errorf("unexpected endpoint: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer daemon.Close()

			config, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, "--server="+daemon.URL, "--resume=saved", "--no-tools"))
			require.NoError(t, err)
			assert.EqualValues(t, 2, settingsCalls.Load())
			assert.Equal(t, "saved", config.ConversationID)
			assert.Equal(t, test.savedProfile, config.Profile)
			assert.Equal(t, "saved-model", config.Model)
			assert.Equal(t, []string{"saved-model"}, config.ModelOptions)
			assert.Equal(t, "high", config.ReasoningEffort)
			assert.Equal(t, []string{"high"}, config.ReasoningEffortOptions)
			assert.False(t, config.ReasoningEffortExplicit)
			assert.Equal(t, "stored-environment", config.EnvironmentProfile)
			assert.Equal(t, "/runner-only/saved", config.CWD)
			assert.Equal(t, "/runner-only/saved", config.DefaultCWD)
			runner := config.Runner.(*configuredChatRunner)
			assert.Equal(t, "stored-runner", runner.runnerID)
			assert.Equal(t, "/runner-only/saved", runner.defaultCWD)
			assert.Equal(t, &llmtypes.ExecutionOptions{NoTools: new(true)}, runner.options)
			if test.catalogFails {
				assert.Equal(t, []string{test.savedProfile}, config.ProfileOptions)
				assert.Nil(t, config.ProfileSettings)
				return
			}
			assert.Equal(t, []string{"live", "other"}, config.ProfileOptions)
			require.Len(t, config.ProfileSettings, 2)
			for _, profile := range config.ProfileOptions {
				assert.Equal(t, tui.ProfileSettings{
					Model:                  profile + "-model",
					ModelOptions:           []string{profile + "-model", profile + "-alternative"},
					ReasoningEffort:        "low",
					ReasoningEffortOptions: []string{"low", "medium"},
				}, config.ProfileSettings[profile])
			}
		})
	}
}

// The TUI /about dialog discovers server and runner details through these methods.
var _ interface {
	ServerStatus(context.Context) (chatpkg.ServerStatus, error)
	RunnerStatus(context.Context, chatpkg.WorkspaceTarget) (chatpkg.RunnerStatus, error)
} = (*configuredChatRunner)(nil)

func TestConfiguredChatRunnerStatusSelectionWithoutDiscovery(t *testing.T) {
	var paths []string
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Empty(t, r.URL.Query().Get("options"))
		switch {
		case r.URL.Path == "/api/conversations/missing":
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/api/conversations/"):
			assert.Equal(t, "stream", r.URL.Query().Get("format"))
			id := strings.TrimPrefix(r.URL.Path, "/api/conversations/")
			require.NoError(t, json.NewEncoder(w).Encode(map[string]string{"runnerId": id + "-runner"}))
		case strings.HasPrefix(r.URL.Path, "/api/runners/"):
			require.NoError(t, json.NewEncoder(w).Encode(runnerregistry.Runner{
				ID:     strings.TrimPrefix(r.URL.Path, "/api/runners/"),
				Status: runnerregistry.RunnerStatusOffline,
			}))
		case r.URL.Path == "/api/auth/me":
			_, _ = w.Write([]byte(`{"roles":["admin"]}`))
		default:
			t.Errorf("status must not execute workspace discovery: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer daemon.Close()
	client, err := chatpkg.NewClient(daemon.URL, "", "")
	require.NoError(t, err)
	runner := &configuredChatRunner{Client: client, runnerID: "configured"}

	for _, test := range []struct {
		name       string
		target     chatpkg.WorkspaceTarget
		wantRunner string
		wantPaths  []string
		wantError  bool
	}{
		{
			name:       "new conversation uses configured runner",
			wantRunner: "configured",
			wantPaths:  []string{"/api/runners/configured", "/api/auth/me"},
		},
		{
			name:       "explicit target overrides configured runner",
			target:     chatpkg.WorkspaceTarget{RunnerID: "explicit"},
			wantRunner: "explicit",
			wantPaths:  []string{"/api/runners/explicit", "/api/auth/me"},
		},
		{
			name:       "saved conversation overrides configured runner",
			target:     chatpkg.WorkspaceTarget{ConversationID: "first"},
			wantRunner: "first-runner",
			wantPaths:  []string{"/api/conversations/first", "/api/runners/first-runner", "/api/auth/me"},
		},
		{
			name:       "switched conversation overrides explicit and configured runners",
			target:     chatpkg.WorkspaceTarget{ConversationID: "second", RunnerID: "explicit"},
			wantRunner: "second-runner",
			wantPaths:  []string{"/api/conversations/second", "/api/runners/second-runner", "/api/auth/me"},
		},
		{
			name:      "missing saved conversation must not fall back",
			target:    chatpkg.WorkspaceTarget{ConversationID: "missing", RunnerID: "explicit"},
			wantPaths: []string{"/api/conversations/missing"},
			wantError: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			paths = nil

			status, err := runner.RunnerStatus(t.Context(), test.target)

			assert.Equal(t, test.wantPaths, paths)
			assert.Equal(t, "configured", runner.runnerID)
			if test.wantError {
				require.ErrorContains(t, err, "could not load the conversation's runner")
				assert.Nil(t, status.Runner)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, status.Runner)
			assert.Equal(t, test.wantRunner, status.Runner.ID)
		})
	}
}

func TestConfiguredChatRunnerAppliesPickedModelOverCLIOptions(t *testing.T) {
	for _, test := range []struct {
		name       string
		cliOptions *llmtypes.ExecutionOptions
		effort     string
		want       *llmtypes.ExecutionOptions
	}{
		{
			name: "without CLI options",
			want: &llmtypes.ExecutionOptions{Model: new("picked-model")},
		},
		{
			name:       "CLI options are preserved and not mutated",
			cliOptions: &llmtypes.ExecutionOptions{Model: new("central"), NoTools: new(false), NoSkills: new(true)},
			want:       &llmtypes.ExecutionOptions{Model: new("picked-model"), NoTools: new(false), NoSkills: new(true)},
		},
		{
			name:       "picked effort replaces the CLI effort",
			cliOptions: &llmtypes.ExecutionOptions{ReasoningEffort: new("high")},
			effort:     "low",
			want:       &llmtypes.ExecutionOptions{Model: new("picked-model")},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var submitted chatpkg.ChatRequest
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/conversations/saved":
					require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
						"id":       "saved",
						"cwd":      "/workspace",
						"runnerId": "runner",
						"model":    "picked-model",
					}))
				case "/api/chat":
					require.NoError(t, json.NewDecoder(r.Body).Decode(&submitted))
					w.Header().Set("Content-Type", "application/x-ndjson")
					require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ChatEvent{Kind: "done", ConversationID: "saved"}))
				default:
					http.NotFound(w, r)
				}
			}))
			defer daemon.Close()
			client, err := chatpkg.NewClient(daemon.URL, "", "")
			require.NoError(t, err)
			runner := &configuredChatRunner{Client: client, options: test.cliOptions.Clone()}
			_, err = runner.Run(t.Context(), chatpkg.ChatRequest{
				ConversationID:  "saved",
				Message:         "continue",
				ReasoningEffort: test.effort,
				Options: &llmtypes.ExecutionOptions{
					Model:   new("picked-model"),
					NoTools: new(true),
				},
			}, &remoteRunSink{output: io.Discard, diagnostics: io.Discard})
			require.NoError(t, err)
			assert.Equal(t, test.want, submitted.Options)
			assert.Equal(t, test.effort, submitted.ReasoningEffort)
			assert.Equal(t, test.cliOptions, runner.options, "selection must not mutate shared CLI defaults")
		})
	}
}

func TestConfiguredChatRunnerLoadsSavedVoiceTranscript(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/conversations/saved", r.URL.Path)
		assert.Empty(t, r.URL.Query().Get("format"),
			"use the Web UI's persisted transcript projection")
		_, err := w.Write([]byte(`{
			"id":"saved","messages":[
				{"id":"voice:user","anchor":0,"role":"user","content":"spoken request"},
				{"id":"voice:assistant","anchor":0,"role":"assistant","content":"spoken reply"}
			]
		}`))
		require.NoError(t, err)
	}))
	defer daemon.Close()
	client, err := chatpkg.NewClient(daemon.URL, "", "")
	require.NoError(t, err)
	runner := &configuredChatRunner{Client: client}
	history, err := runner.LoadConversation(t.Context(), "saved")
	require.NoError(t, err)
	require.Len(t, history.Messages, 2)
	assert.Equal(t, "voice:user", history.Messages[0].ID)
	assert.Equal(t, "voice:assistant", history.Messages[1].ID)
	assert.Equal(t, "spoken reply", history.Messages[1].Content)
}

func TestConfiguredChatRunnerRealtimePreservesCLIOptionsAndSavedAffinity(t *testing.T) {
	cliOptions := &llmtypes.ExecutionOptions{
		Model:        new("central"),
		NoTools:      new(true),
		NoExtensions: new(true),
		NoSkills:     new(true),
	}
	var submitted struct {
		Chat chatpkg.ChatRequest `json:"chat"`
	}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/conversations/saved":
			assert.Equal(t, "stream", r.URL.Query().Get("format"),
				"affinity must fail closed on runner lookup errors")
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"id": "saved", "cwd": "/workspace", "runnerId": "runner",
				"profile": "coding", "environmentProfile": "sandbox",
			}))
		case "/api/realtime":
			require.Equal(t, http.MethodPost, r.Method)
			require.NoError(t, json.NewDecoder(r.Body).Decode(&submitted))
			require.NoError(t, json.NewEncoder(w).Encode(chatpkg.RealtimeSession{
				ID: "call", ConversationID: "saved", Answer: "answer",
			}))
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(daemon.Close)
	client, err := chatpkg.NewClient(daemon.URL, "", "")
	require.NoError(t, err)
	runner := &configuredChatRunner{
		Client:     client,
		options:    cliOptions.Clone(),
		runnerID:   "default",
		defaultCWD: "/default",
	}
	session, err := runner.StartRealtime(t.Context(), "offer", chatpkg.ChatRequest{
		ConversationID: " saved ",
		Options: &llmtypes.ExecutionOptions{
			Model:        new("picked-model"),
			NoTools:      new(false),
			NoExtensions: new(false),
			NoSkills:     new(false),
		},
	}, "cedar")
	require.NoError(t, err)
	assert.Equal(t, "call", session.ID)
	assert.Equal(t, "/workspace", session.CWD)
	assert.Equal(t, &llmtypes.ExecutionOptions{
		Model:        new("picked-model"),
		NoTools:      new(true),
		NoExtensions: new(true),
		NoSkills:     new(true),
	}, submitted.Chat.Options)
	assert.Equal(t, cliOptions, runner.options, "voice must not mutate shared CLI defaults")
	assert.Equal(t, "saved", submitted.Chat.ConversationID)
	assert.Equal(t, "runner", submitted.Chat.RunnerID)
	assert.Equal(t, "/workspace", submitted.Chat.CWD)
	assert.Equal(t, "sandbox", submitted.Chat.EnvironmentProfile)
}

func TestConfiguredChatRunnerRealtimeCreatesConversation(t *testing.T) {
	var submitted struct {
		Chat chatpkg.ChatRequest `json:"chat"`
	}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/conversations/new":
			http.NotFound(w, r)
		case "/api/chat/slash-commands":
			assert.Equal(t, "runner", r.URL.Query().Get("runnerId"))
			assert.Equal(t, "coding", r.URL.Query().Get("profile"))
			assert.Equal(t, "sandbox", r.URL.Query().Get("environmentProfile"))
			assert.Equal(t, "~/project", r.URL.Query().Get("cwd"))
			require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceDiscoverResult{
				CWD:                "/resolved/project",
				EnvironmentProfile: "sandbox",
			}))
		case "/api/realtime":
			require.NoError(t, json.NewDecoder(r.Body).Decode(&submitted))
			require.NoError(t, json.NewEncoder(w).Encode(chatpkg.RealtimeSession{
				ID: "call", ConversationID: "new", Answer: "answer",
			}))
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(daemon.Close)
	client, err := chatpkg.NewClient(daemon.URL, "", "")
	require.NoError(t, err)
	runner := &configuredChatRunner{
		Client: client, runnerID: "runner",
		options: &llmtypes.ExecutionOptions{Model: new("cli-model"), NoTools: new(true)},
	}
	session, err := runner.StartRealtime(t.Context(), "offer", chatpkg.ChatRequest{
		ConversationID: "new", Profile: "coding", CWD: "~/project",
		EnvironmentProfile: "sandbox", ReasoningEffort: "high",
		Options: &llmtypes.ExecutionOptions{Model: new("picked-model")},
	}, "")
	require.NoError(t, err)
	assert.Equal(t, "new", session.ConversationID)
	assert.Equal(t, "/resolved/project", session.CWD,
		"the TUI must send the saved workspace afterwards")
	assert.Equal(t, chatpkg.ChatRequest{
		ConversationID: "new", Profile: "coding", RunnerID: "runner", CWD: "/resolved/project",
		EnvironmentProfile: "sandbox", ReasoningEffort: "high",
		Options: &llmtypes.ExecutionOptions{
			Model:   new("picked-model"),
			NoTools: new(true),
		},
		ClientCapabilities: &chatpkg.ChatClientCapabilities{},
	}, submitted.Chat)
}

func TestConfiguredChatRunnerRealtimePreservesSavedConversationAffinity(t *testing.T) {
	for _, test := range []struct {
		name, explicitRunner, wantError string
		request                         chatpkg.ChatRequest
	}{
		{name: "empty", wantError: "conversation ID is required"},
		{
			name:           "runner",
			explicitRunner: "other",
			request:        chatpkg.ChatRequest{ConversationID: "saved"},
			wantError:      "different runner",
		},
		{
			name:      "directory",
			request:   chatpkg.ChatRequest{ConversationID: "saved", CWD: "/other"},
			wantError: "working directory cannot be changed",
		},
		{
			name:      "profile",
			request:   chatpkg.ChatRequest{ConversationID: "saved", Profile: "other"},
			wantError: "model profile cannot be changed",
		},
		{
			name:      "environment",
			request:   chatpkg.ChatRequest{ConversationID: "saved", EnvironmentProfile: "other"},
			wantError: "runner profile cannot be changed",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			daemon := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet || r.URL.Path != "/api/conversations/saved" {
						t.Errorf("must not negotiate a call or allocate a fresh conversation: %s %s", r.Method, r.URL.Path)
						http.NotFound(w, r)
						return
					}
					require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
						"id": "saved", "cwd": "/workspace", "runnerId": "runner",
					}))
				},
			))
			t.Cleanup(daemon.Close)
			client, err := chatpkg.NewClient(daemon.URL, "", "")
			require.NoError(t, err)
			runner := &configuredChatRunner{Client: client, explicitRunnerID: test.explicitRunner}
			_, err = runner.StartRealtime(t.Context(), "offer", test.request, "")
			require.ErrorContains(t, err, test.wantError)
		})
	}
}

func TestPrepareDaemonChatFollowResolvesDirectoryWithoutLoadingExtensions(t *testing.T) {
	var resolutions atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/chat/settings":
			require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{DefaultRunnerID: "runner", DefaultRunnerReady: true}))
		case "/api/chat/cwd-suggestions":
			resolutions.Add(1)
			assert.False(t, r.URL.Query().Has("options"))
			if r.URL.Query().Get("conversationId") == "" {
				assert.Equal(t, "/runner-only/selected", r.URL.Query().Get("cwd"))
				assert.Equal(t, "runner", r.URL.Query().Get("runnerId"))
			} else {
				assert.Equal(t, "saved", r.URL.Query().Get("conversationId"))
			}
			require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceCWDHintsResult{BaseDir: "/runner-only/selected"}))
		case "/api/conversations":
			assert.Equal(t, "/runner-only/selected", r.URL.Query().Get("cwd"))
			assert.Equal(t, "1", r.URL.Query().Get("limit"))
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"conversations": []convtypes.ConversationSummary{{ID: "saved"}}}))
		case "/api/conversations/saved":
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"id": "saved", "cwd": "/runner-only/selected", "runnerId": "runner", "profile": "default", "reasoningEffort": "medium"}))
		default:
			assert.Fail(t, "unexpected endpoint during chat preparation", r.URL.Path)
			http.Error(w, "must not load extensions", http.StatusInternalServerError)
		}
	}))
	defer daemon.Close()

	config, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, "--server="+daemon.URL, "--follow", "--cwd=/runner-only/selected", "--no-extensions"))
	require.NoError(t, err)
	assert.Equal(t, "saved", config.ConversationID)
	assert.Equal(t, "/runner-only/selected", config.CWD)
	assert.EqualValues(t, 2, resolutions.Load())
}

func TestPrepareDaemonChatRejectsUnsupportedFlagsBeforeHTTP(t *testing.T) {
	var calls atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer daemon.Close()
	for _, flags := range [][]string{{"--sysprompt=/client/prompt"}, {"--max-turns=-1"}, {"--follow", "--resume=saved"}, {"--follow"}} {
		_, err := prepareDaemonChat(t.Context(), daemonChatCommandForTest(t, append([]string{"--server=" + daemon.URL}, flags...)...))
		require.Error(t, err)
	}
	assert.Zero(t, calls.Load())
}

func TestDaemonChatProcessFailsWithoutLocalFallback(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "daemon unavailable", http.StatusServiceUnavailable)
	}))
	defer daemon.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	root := t.TempDir()
	invalidStore := filepath.Join(root, "no-local-state")
	require.NoError(t, os.WriteFile(invalidStore, []byte("not a directory"), 0o600))
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "KODELET_TEST_CLI_PROCESS=1", "KODELET_BASE_PATH=" + invalidStore, "KODELET_SERVER=" + daemon.URL}
	process := daemonCLIProcess(ctx, t, root, env, "chat", "--auth-token=client")
	output, err := process.CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(output), "could not start chat")
	assert.NotContains(t, strings.ToLower(string(output)), "database")
}

func TestConfiguredChatRunnerMessageHistoryUsesSelectedTarget(t *testing.T) {
	for _, scenario := range []string{"configured", "explicit", "default", "saved", "unavailable-default"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/chat/settings":
					assert.Contains(t, []string{"default", "unavailable-default"}, scenario)
					require.NoError(t, json.NewEncoder(w).Encode(chatpkg.ControlPlaneChatSettings{DefaultRunnerID: "default", DefaultRunnerReady: scenario == "default"}))
				case "/api/chat/message-history":
					calls.Add(1)
					assert.False(t, r.URL.Query().Has("options"), "history access must not execute extensions or carry run restrictions")
					if scenario == "saved" {
						assert.Equal(t, "saved", r.URL.Query().Get("conversationId"))
						assert.False(t, r.URL.Query().Has("runnerId"))
						assert.False(t, r.URL.Query().Has("cwd"))
						assert.False(t, r.URL.Query().Has("environmentProfile"))
					} else {
						assert.Equal(t, scenario, r.URL.Query().Get("runnerId"))
						assert.Equal(t, "/runner/project", r.URL.Query().Get("cwd"))
						assert.Equal(t, "environment", r.URL.Query().Get("environmentProfile"))
					}
					require.NoError(t, json.NewEncoder(w).Encode(protocol.WorkspaceMessageHistoryResult{CWD: "/runner/project", ScopeCWD: "/runner/project", Messages: []string{"previous raw message"}}))
				default:
					assert.Fail(t, "unexpected history endpoint", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client, err := chatpkg.NewClient(server.URL, "", "wrong-promoted-runner")
			require.NoError(t, err)
			runner := &configuredChatRunner{Client: client, runnerID: "configured", defaultCWD: "/runner/project", environmentProfile: "environment", options: &llmtypes.ExecutionOptions{NoExtensions: new(true)}}
			target := chatpkg.WorkspaceTarget{}
			switch scenario {
			case "explicit":
				target.RunnerID = "explicit"
			case "default", "unavailable-default":
				runner.runnerID = ""
			case "saved":
				target.ConversationID = "saved"
			}
			result, loadErr := runner.LoadMessageHistory(t.Context(), target)
			appendErr := runner.AppendMessageHistory(t.Context(), target, messagehistory.Entry{Text: "raw composer message"})
			if scenario == "unavailable-default" {
				require.ErrorContains(t, loadErr, "default runner is unavailable")
				require.ErrorContains(t, appendErr, "default runner is unavailable")
				assert.Zero(t, calls.Load())
			} else {
				require.NoError(t, loadErr)
				require.NoError(t, appendErr)
				assert.Equal(t, []string{"previous raw message"}, result.Messages)
				assert.EqualValues(t, 2, calls.Load())
			}
		})
	}
}
