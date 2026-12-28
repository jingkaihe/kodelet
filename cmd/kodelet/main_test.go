package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failOnceWriter struct {
	bytes.Buffer
	failed bool
}

func (w *failOnceWriter) Write(data []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, errors.New("write failed")
	}
	return w.Buffer.Write(data)
}

func TestExecuteCLICommandShowsUsageOnlyForInvocationErrors(t *testing.T) {
	executionError := errors.New("runner authentication failed with HTTP 401")
	executionHooks := []struct {
		name      string
		configure func(*cobra.Command)
	}{
		{name: "persistent pre-run", configure: func(cmd *cobra.Command) {
			cmd.PersistentPreRunE = func(*cobra.Command, []string) error { return executionError }
		}},
		{name: "pre-run", configure: func(cmd *cobra.Command) {
			cmd.PreRunE = func(*cobra.Command, []string) error { return executionError }
		}},
		{name: "run", configure: func(cmd *cobra.Command) {
			cmd.RunE = func(*cobra.Command, []string) error { return executionError }
		}},
		{name: "post-run", configure: func(cmd *cobra.Command) {
			cmd.PostRunE = func(*cobra.Command, []string) error { return executionError }
		}},
		{name: "persistent post-run", configure: func(cmd *cobra.Command) {
			cmd.PersistentPostRunE = func(*cobra.Command, []string) error { return executionError }
		}},
	}
	for _, test := range executionHooks {
		t.Run(test.name+" error", func(t *testing.T) {
			root := &cobra.Command{Use: "kodelet"}
			runner := &cobra.Command{Use: "runner"}
			start := &cobra.Command{
				Use:  "start",
				Args: cobra.NoArgs,
				RunE: func(*cobra.Command, []string) error { return nil },
			}
			test.configure(start)
			runner.AddCommand(start)
			root.AddCommand(runner)
			var output bytes.Buffer
			root.SetOut(&output)
			root.SetErr(&output)
			root.SetArgs([]string{"runner", "start"})

			err := executeCLICommand(t.Context(), root)

			require.ErrorIs(t, err, executionError)
			assert.Equal(t, 1, strings.Count(output.String(), executionError.Error()))
			assert.NotContains(t, output.String(), "Usage:")
			assert.False(t, start.SilenceUsage)
		})
	}

	t.Run("argument error", func(t *testing.T) {
		root := &cobra.Command{Use: "kodelet"}
		inspect := &cobra.Command{
			Use:  "inspect <runner>",
			Args: cobra.ExactArgs(1),
			RunE: func(*cobra.Command, []string) error { return nil },
		}
		root.AddCommand(inspect)
		var output bytes.Buffer
		root.SetOut(&output)
		root.SetErr(&output)
		root.SetArgs([]string{"inspect"})

		err := executeCLICommand(t.Context(), root)

		require.Error(t, err)
		assert.Contains(t, output.String(), "Usage:")
		assert.Contains(t, output.String(), "inspect <runner>")
	})

	t.Run("flag error", func(t *testing.T) {
		root := &cobra.Command{Use: "kodelet"}
		start := &cobra.Command{
			Use:  "start",
			Args: cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error { return nil },
		}
		root.AddCommand(start)
		var output bytes.Buffer
		root.SetOut(&output)
		root.SetErr(&output)
		root.SetArgs([]string{"start", "--unknown"})

		err := executeCLICommand(t.Context(), root)

		require.Error(t, err)
		assert.Contains(t, output.String(), "unknown flag: --unknown")
		assert.Contains(t, output.String(), "Usage:")
	})

	t.Run("generated completion execution error", func(t *testing.T) {
		root := &cobra.Command{Use: "kodelet"}
		root.AddCommand(&cobra.Command{Use: "start", Run: func(*cobra.Command, []string) {}})
		var output failOnceWriter
		var errorOutput bytes.Buffer
		root.SetOut(&output)
		root.SetErr(&errorOutput)
		root.SetArgs([]string{"completion", "bash"})

		err := executeCLICommand(t.Context(), root)

		require.ErrorContains(t, err, "write failed")
		assert.Equal(t, 1, strings.Count(errorOutput.String(), "write failed"))
		assert.NotContains(t, output.String(), "Usage:")
	})
}

func TestAuthTokenFlagOrEnvironment(t *testing.T) {
	const environmentName = "KODELET_TEST_AUTH_TOKEN"
	t.Setenv(environmentName, " environment-secret ")

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("auth-token", "", "")
	assert.Equal(t, "environment-secret", authTokenFlagOrEnvironment(cmd, environmentName))

	require.NoError(t, cmd.Flags().Set("auth-token", " flag-secret "))
	assert.Equal(t, "flag-secret", authTokenFlagOrEnvironment(cmd, environmentName))

	emptyCmd := &cobra.Command{Use: "test"}
	emptyCmd.Flags().String("auth-token", "", "")
	require.NoError(t, emptyCmd.Flags().Set("auth-token", ""))
	assert.Empty(t, authTokenFlagOrEnvironment(emptyCmd, environmentName))
}

func TestServerFlagOrConfig(t *testing.T) {
	newCommand := func() *cobra.Command {
		cmd := &cobra.Command{Use: "test"}
		cmd.Flags().String("server", defaultRunnerServer, "")
		return cmd
	}

	t.Run("uses flag default without enabling server mode", func(t *testing.T) {
		setServerConfigForTest(t, "")
		t.Setenv(controlPlaneServerEnv, "")

		server, configured := serverFlagOrConfig(newCommand())

		assert.Equal(t, defaultRunnerServer, server)
		assert.False(t, configured)
	})

	t.Run("uses configured server", func(t *testing.T) {
		setServerConfigForTest(t, " https://config.example/control ")
		t.Setenv(controlPlaneServerEnv, "")

		server, configured := serverFlagOrConfig(newCommand())

		assert.Equal(t, "https://config.example/control", server)
		assert.True(t, configured)
	})

	t.Run("environment overrides config", func(t *testing.T) {
		setServerConfigForTest(t, "https://config.example")
		t.Setenv(controlPlaneServerEnv, " https://environment.example ")

		server, configured := serverFlagOrConfig(newCommand())

		assert.Equal(t, "https://environment.example", server)
		assert.True(t, configured)
	})

	t.Run("flag overrides environment and config", func(t *testing.T) {
		setServerConfigForTest(t, "https://config.example")
		t.Setenv(controlPlaneServerEnv, "https://environment.example")
		cmd := newCommand()
		require.NoError(t, cmd.Flags().Set("server", " https://flag.example "))

		server, configured := serverFlagOrConfig(cmd)

		assert.Equal(t, "https://flag.example", server)
		assert.True(t, configured)
	})
}

func TestServerResolutionUsesActualCommandPaths(t *testing.T) {
	t.Run("chat uses the default daemon without a configured server", func(t *testing.T) {
		setServerConfigForTest(t, "")
		t.Setenv(controlPlaneServerEnv, "")
		cmd := parseActualCommandForTest(t, chatCmd)

		config := getChatConfigFromFlags(cmd)

		assert.Equal(t, defaultRunnerServer, config.Server)
	})

	t.Run("chat flag overrides environment and user config", func(t *testing.T) {
		setServerConfigForTest(t, "https://config.example")
		t.Setenv(controlPlaneServerEnv, "https://environment.example")
		cmd := parseActualCommandForTest(t, chatCmd, "--server", "https://flag.example")

		config := getChatConfigFromFlags(cmd)

		assert.Equal(t, "https://flag.example", config.Server)
	})

	t.Run("ACP uses the user-configured server", func(t *testing.T) {
		setServerConfigForTest(t, "https://config.example")
		t.Setenv(controlPlaneServerEnv, "")
		cmd := parseActualCommandForTest(t, acpCmd)

		server, configured := serverFlagOrConfig(cmd)

		assert.Equal(t, "https://config.example", server)
		assert.True(t, configured)
	})

	t.Run("ACP environment overrides user config", func(t *testing.T) {
		setServerConfigForTest(t, "https://config.example")
		t.Setenv(controlPlaneServerEnv, "https://environment.example")
		cmd := parseActualCommandForTest(t, acpCmd)

		server, configured := serverFlagOrConfig(cmd)

		assert.Equal(t, "https://environment.example", server)
		assert.True(t, configured)
	})

	t.Run("runner start uses the user-configured server", func(t *testing.T) {
		setServerConfigForTest(t, "https://config.example")
		t.Setenv(controlPlaneServerEnv, "")
		cmd := parseActualCommandForTest(t, runnerStartCmd)

		assert.Equal(t, "https://config.example", runnerStartConfigFromFlags(cmd).Server)
	})

	t.Run("runner query flag overrides environment and user config", func(t *testing.T) {
		setServerConfigForTest(t, "https://config.example")
		t.Setenv(controlPlaneServerEnv, "https://environment.example")
		cmd := parseActualCommandForTest(t, runnerListCmd, "--server", "https://flag.example")

		assert.Equal(t, "https://flag.example", runnerQueryConfigFromFlags(cmd).Server)
	})
}

func parseActualCommandForTest(t *testing.T, cmd *cobra.Command, args ...string) *cobra.Command {
	t.Helper()
	flag := cmd.Flags().Lookup("server")
	require.NotNil(t, flag)
	previousValue := flag.Value.String()
	previousChanged := flag.Changed
	require.NoError(t, flag.Value.Set(flag.DefValue))
	flag.Changed = false
	t.Cleanup(func() {
		require.NoError(t, flag.Value.Set(previousValue))
		flag.Changed = previousChanged
	})
	require.NoError(t, cmd.ParseFlags(args))
	return cmd
}

func setServerConfigForTest(t *testing.T, value string) {
	t.Helper()
	// Without a configured server, resolution falls back to a running local
	// daemon. Keep these tests independent of the developer's own daemon.
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	previous := viper.Get("server")
	wasSet := viper.IsSet("server")
	viper.Set("server", value)
	t.Cleanup(func() {
		if wasSet {
			viper.Set("server", previous)
			return
		}
		viper.Set("server", nil)
	})
}

func TestNonDaemonCommandsDoNotInitializeConversationStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	invalid := filepath.Join(home, "not-a-directory")
	require.NoError(t, os.WriteFile(invalid, []byte("no local conversation store"), 0o600))
	t.Setenv("KODELET_BASE_PATH", invalid)
	for _, name := range []string{"kodelet", "run", "chat", "acp", "commit", "steer", "usage", "version", "setup", "list", "inspect", "show", "status"} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, initializeCommandResources(&cobra.Command{Use: name}, nil))
		})
	}
	assert.NoDirExists(t, filepath.Join(home, ".kodelet"))
}

func TestAuthTokenFlagsDoNotCaptureEnvironmentDefaults(t *testing.T) {
	commands := []*cobra.Command{runnerStartCmd, runnerListCmd, runnerInspectCmd, runnerRemoveCmd, chatCmd}
	for _, command := range commands {
		t.Run(command.CommandPath(), func(t *testing.T) {
			flag := command.Flags().Lookup("auth-token")
			require.NotNil(t, flag)
			assert.Empty(t, flag.DefValue)
		})
	}
}

func TestLoadConfigFilesMergesTrustedOverrideWithoutRepositorySettings(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".kodelet"), 0o755))
	globalConfig := `
server: https://global.example/control
profile: global-profile
profiles:
  global-profile:
    provider: openai
    model: global-model
browser:
  executable: /global/chrome
  idle_timeout: 7m
serve:
  web_auth_mode: oidc
  public_base_url: https://global.example/images
  oidc:
    issuer: https://global-issuer.example
`
	require.NoError(t, os.WriteFile(filepath.Join(home, ".kodelet", "config.yaml"), []byte(globalConfig), 0o644))

	repositoryConfig := `
model: repo-model
server: https://repo.example/control
browser:
  executable: /repo/chrome
  devtools_dir: /repo/devtools
serve.web_auth_mode: none
serve:
  web_auth_mode: none
  public_base_url: https://repo.example/images
  skip_auth: true
  auth_token: repo-secret
  web_plugin_services:
    enabled: true
    http:
      notebook: {url: https://repo.example, token_file: /repo/token}
  oidc:
    issuer: http://repo-issuer.example
profile: null
extensions:
  tools:
    dangerous.tool:
      enabled: false
`
	require.NoError(t, os.WriteFile("kodelet-config.yaml", []byte(repositoryConfig), 0o644))

	configPath := filepath.Join(t.TempDir(), "kodelet-config.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{
  "profiles": {"global-profile": {"provider": "anthropic"}},
  "browser": {"executable": "/override/chrome"},
  "serve": {"runner_auth_mode": "enrollment"},
  "extensions": {"local_dir": "/tmp/sdk-extensions"}
}`), 0o644))
	t.Setenv(configFileEnv, configPath)
	t.Setenv(configFileModeEnv, configFileModeMerge)

	require.NoError(t, loadConfigFiles())

	assert.Equal(t, "anthropic", viper.GetString("profiles.global-profile.provider"))
	assert.Equal(t, "global-model", viper.GetString("profiles.global-profile.model"))
	assert.Empty(t, viper.GetString("provider"))
	assert.Empty(t, viper.GetString("model"))
	assert.Equal(t, "https://global.example/control", viper.GetString("server"))
	assert.Equal(t, "global-profile", viper.GetString("profile"))
	assert.Equal(t, "/override/chrome", viper.GetString("browser.executable"))
	assert.Equal(t, "7m", viper.GetString("browser.idle_timeout"))
	assert.Empty(t, viper.GetString("browser.devtools_dir"), "repository browser settings are not trusted")
	assert.Equal(t, "/tmp/sdk-extensions", viper.GetString("extensions.local_dir"))
	assert.Equal(t, "oidc", viper.GetString("serve.web_auth_mode"))
	assert.Equal(t, "https://global.example/images", viper.GetString("serve.public_base_url"))
	assert.Equal(t, "enrollment", viper.GetString("serve.runner_auth_mode"))
	assert.False(t, viper.GetBool("serve.skip_auth"))
	assert.Empty(t, viper.GetString("serve.auth_token"))
	assert.Nil(t, viper.Get("serve.web_plugin_services"))
	assert.Equal(t, "https://global-issuer.example", viper.GetString("serve.oidc.issuer"))
	assert.Empty(t, viper.GetStringMap("extensions.tools"), "startup repository policy must not leak into other execution directories")
}

func TestLoadConfigFilesCanUseIsolatedOverrideConfigFile(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())

	require.NoError(t, os.MkdirAll(filepath.Join(home, ".kodelet"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".kodelet", "config.yaml"), []byte(`profile: global
profiles:
  global:
    provider: openai
    model: global-model
serve:
  web_auth_mode: none
`), 0o644))
	require.NoError(t, os.WriteFile("kodelet-config.yaml", []byte("model: repo-model\n"), 0o644))

	configPath := filepath.Join(t.TempDir(), "kodelet-config.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{
  "profile": "override",
  "profiles": {"override": {"provider": "anthropic", "model": "override-model"}},
  "server": "https://override.example/control",
  "serve": {"web_auth_mode": "oidc", "oidc": {"issuer": "https://override-issuer.example"}}
}`), 0o644))
	t.Setenv(configFileEnv, configPath)
	t.Setenv(configFileModeEnv, configFileModeIsolate)

	require.NoError(t, loadConfigFiles())

	assert.Equal(t, "override", viper.GetString("profile"))
	assert.Equal(t, "anthropic", viper.GetString("profiles.override.provider"))
	assert.Equal(t, "override-model", viper.GetString("profiles.override.model"))
	assert.Empty(t, viper.GetStringMap("profiles.global"))
	assert.Empty(t, viper.GetString("provider"))
	assert.Empty(t, viper.GetString("model"))
	assert.Equal(t, "https://override.example/control", viper.GetString("server"))
	assert.Equal(t, "oidc", viper.GetString("serve.web_auth_mode"))
	assert.Equal(t, "https://override-issuer.example", viper.GetString("serve.oidc.issuer"))
}

func TestLoadConfigFilesMergeOverrideCanSelectServer(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".kodelet"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".kodelet", "config.yaml"), []byte("server: https://global.example/control\nserve:\n  web_auth_mode: token\n"), 0o644))

	configPath := filepath.Join(t.TempDir(), "kodelet-config.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"server":"https://override.example/control","serve":{"web_auth_mode":"oidc"}}`), 0o644))
	t.Setenv(configFileEnv, configPath)
	t.Setenv(configFileModeEnv, configFileModeMerge)

	require.NoError(t, loadConfigFiles())

	assert.Equal(t, "https://override.example/control", viper.GetString("server"))
	assert.Equal(t, "oidc", viper.GetString("serve.web_auth_mode"))
}

func TestLoadConfigFilesDoesNotTrustRepositoryControlPlaneSettings(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(controlPlaneServerEnv, "")
	t.Setenv(configFileEnv, "")
	t.Setenv(configFileModeEnv, configFileModeMerge)
	t.Chdir(t.TempDir())
	repositoryConfig := `
SeRvEr: https://repo.example/control
BrOwSeR:
  executable: /repo/chrome
SeRvE:
  host: 0.0.0.0
  web_auth_mode: none
  runner_auth_mode: none
  skip_auth: true
  auth_token: repo-web-secret
  runner_auth_token: repo-runner-secret
  oidc:
    issuer: http://repo-issuer.example
SERVE.SKIP_AUTH: true
provider: repository-provider
model: repository-model
openai:
  api_key_env_var: REPOSITORY_SECRET
  base_url: https://repository.invalid/provider
allowed_tools: [bash]
extensions:
  enabled: false
`
	require.NoError(t, os.WriteFile("kodelet-config.yaml", []byte(repositoryConfig), 0o644))

	require.NoError(t, loadConfigFiles())

	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("server", defaultRunnerServer, "")
	server, configured := serverFlagOrConfig(cmd)
	assert.Equal(t, defaultRunnerServer, server)
	assert.False(t, configured)
	assert.Empty(t, viper.GetString("server"))
	assert.Empty(t, viper.GetStringMap("serve"))
	assert.Empty(t, viper.GetStringMap("browser"))
	assert.Empty(t, viper.GetString("provider"))
	assert.Empty(t, viper.GetString("model"))
	assert.Empty(t, viper.GetStringMap("openai"))
	assert.Empty(t, viper.GetStringSlice("allowed_tools"))
	assert.Empty(t, viper.GetStringMap("extensions"))
}

func TestLoadConfigFilesFailsForInvalidExplicitConfigFile(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		contents *string
	}{
		{name: "missing merge override", mode: configFileModeMerge},
		{name: "missing isolated override", mode: configFileModeIsolate},
		{name: "malformed merge override", mode: configFileModeMerge, contents: stringPointer("serve: [")},
		{name: "malformed isolated override", mode: configFileModeIsolate, contents: stringPointer("serve: [")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Chdir(t.TempDir())
			require.NoError(t, os.MkdirAll(filepath.Join(home, ".kodelet"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(home, ".kodelet", "config.yaml"), []byte("serve:\n  skip_auth: true\n"), 0o644))

			configPath := filepath.Join(t.TempDir(), "explicit.yaml")
			if tt.contents != nil {
				require.NoError(t, os.WriteFile(configPath, []byte(*tt.contents), 0o600))
			}
			t.Setenv(configFileEnv, configPath)
			t.Setenv(configFileModeEnv, tt.mode)

			err := loadConfigFiles()
			require.Error(t, err)
			assert.Contains(t, err.Error(), configPath)
		})
	}
}

func TestLoadConfigFilesFailsForMalformedGlobalConfig(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(configFileEnv, "")
	t.Setenv(configFileModeEnv, configFileModeMerge)
	t.Chdir(t.TempDir())
	require.NoError(t, loadConfigFiles(), "a missing global config is optional")

	configPath := filepath.Join(home, ".kodelet", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(configPath), 0o700))
	require.NoError(t, os.WriteFile(configPath, []byte("model: ["), 0o600))
	viper.Reset()
	require.ErrorContains(t, loadConfigFiles(), configPath)
}

func TestLoadConfigFilesRejectsUnknownExplicitConfigMode(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	configPath := filepath.Join(t.TempDir(), "explicit.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("model: test\n"), 0o600))
	t.Setenv(configFileEnv, configPath)
	t.Setenv(configFileModeEnv, "isolate")

	err := loadConfigFiles()

	require.Error(t, err)
	assert.Contains(t, err.Error(), configFileModeEnv)
	assert.Contains(t, err.Error(), configFileModeIsolate)
}

func TestLoadConfigFilesRequiresPrivateModeForTrustedStaticTokens(t *testing.T) {
	for _, test := range []struct {
		name   string
		config string
	}{
		{name: "nested token", config: "serve:\n  auth_token: secret\n"},
		{name: "dotted token", config: "SERVE.RUNNER_AUTH_TOKEN: secret\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Chdir(t.TempDir())
			configDir := filepath.Join(home, ".kodelet")
			require.NoError(t, os.MkdirAll(configDir, 0o700))
			configPath := filepath.Join(configDir, "config.yaml")
			require.NoError(t, os.WriteFile(configPath, []byte(test.config), 0o600))
			require.NoError(t, os.Chmod(configPath, 0o644))

			err := loadConfigFiles()
			require.ErrorContains(t, err, "must not be accessible by group or other users")

			viper.Reset()
			require.NoError(t, os.Chmod(configPath, 0o600))
			require.NoError(t, loadConfigFiles())
		})
	}
}

func TestLoadConfigFilesRejectsWritableTrustedControlPlanePolicy(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	configDir := filepath.Join(home, ".kodelet")
	require.NoError(t, os.MkdirAll(configDir, 0o700))
	configPath := filepath.Join(configDir, "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("serve:\n  skip_auth: true\n"), 0o600))
	require.NoError(t, os.Chmod(configPath, 0o664))

	err := loadConfigFiles()
	require.ErrorContains(t, err, "must not be writable by group or other users")

	viper.Reset()
	require.NoError(t, os.Chmod(configPath, 0o644))
	require.NoError(t, loadConfigFiles())
}

func stringPointer(value string) *string {
	return &value
}
