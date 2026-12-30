package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/cmd/internal/localserver"
	"github.com/jingkaihe/kodelet/pkg/controlplane"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeBrowserPolicyIsOptIn(t *testing.T) {
	previous := viper.AllSettings()
	viper.Reset()
	t.Cleanup(func() {
		viper.Reset()
		require.NoError(t, viper.MergeConfigMap(previous))
	})
	setServeModelProfileForTest(t)
	assert.False(t, NewServeConfig().BrowserEnabled)
	viper.Set("serve.browser_enabled", true)
	config := getServeConfigFromFlags(newServeCommandForTest())
	require.NoError(t, config.ConfigError)
	assert.True(t, config.BrowserEnabled)
	config.EmbeddedRunner = false
	server, err := buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	assert.True(t, server.BrowserEnabled)
	cmd := newServeCommandForTest()
	require.NoError(t, cmd.Flags().Set("browser-enabled", "false"))
	assert.False(t, getServeConfigFromFlags(cmd).BrowserEnabled, "explicit flag overrides trusted configuration")
}

func TestServeWebPluginServices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin-token")
	require.NoError(t, os.WriteFile(path, []byte("service-only\n"), 0o600))
	setTrustedServeConfigForTest(t, map[string]any{
		"embedded_runner": false,
		"web_plugin_services": map[string]any{
			"enabled": true,
			"http": map[string]any{
				"my-bots": map[string]any{"url": "https://example.org/rpc", "token_file": path},
			},
		},
	})
	config := getServeConfigFromFlags(newServeCommandForTest())
	server, err := buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	assert.True(t, server.WebPluginServicesEnabled)
	assert.Contains(t, server.WebPluginHTTP, "my-bots")
	config.WebAuthMode = controlplane.WebAuthModeNone
	_, err = buildControlPlaneServerConfig(config)
	require.ErrorContains(t, err, "requires token or OIDC")
	config.WebAuthMode = controlplane.WebAuthModeToken
	require.NoError(t, os.Chmod(path, 0o640))
	_, err = buildControlPlaneServerConfig(config)
	require.ErrorContains(t, err, "serve.web_plugin_services.http.my-bots.token_file")
	assert.NotContains(t, err.Error(), "service-only")
	config.WebPluginServices.Enabled = false
	server, err = buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	assert.False(t, server.WebPluginServicesEnabled)
	assert.Empty(t, server.WebPluginHTTP)
}

func TestValidateServeConfig(t *testing.T) {
	tests := []struct {
		name          string
		config        *ServeConfig
		expectedError string
	}{
		{
			name: "valid config",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 0.8,
			},
		},
		{
			name: "valid IP address",
			config: &ServeConfig{
				Host:         "127.0.0.1",
				Port:         8080,
				CompactRatio: 0.8,
			},
		},
		{
			name: "valid 0.0.0.0",
			config: &ServeConfig{
				Host:         "0.0.0.0",
				Port:         3000,
				CompactRatio: 0.8,
			},
		},
		{
			name: "empty host",
			config: &ServeConfig{
				Host: "",
				Port: 8080,
			},
			expectedError: "host cannot be empty",
		},
		{
			name: "invalid host with space",
			config: &ServeConfig{
				Host: "local host",
				Port: 8080,
			},
			expectedError: "invalid host: local host",
		},
		{
			name: "invalid host with colon",
			config: &ServeConfig{
				Host: "localhost:8080",
				Port: 8080,
			},
			expectedError: "invalid host: localhost:8080",
		},
		{
			name: "port too low",
			config: &ServeConfig{
				Host: "localhost",
				Port: -1,
			},
			expectedError: "port must be between 0 and 65535",
		},
		{
			name: "port too high",
			config: &ServeConfig{
				Host: "localhost",
				Port: 65536,
			},
			expectedError: "port must be between 0 and 65535",
		},
		{
			name: "privileged port warning",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         80,
				CompactRatio: 0.8,
			},
			// No error expected, just a warning logged
		},
		{
			name: "invalid compact ratio",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 1.5,
			},
			expectedError: "compact-ratio must be greater than 0.0 and less than or equal to 1.0",
		},
		{
			name: "zero compact ratio",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 0,
			},
			expectedError: "compact-ratio must be greater than 0.0 and less than or equal to 1.0",
		},
		{
			name: "auth token conflicts with skip auth",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 0.8,
				AuthToken:    "secret",
				SkipAuth:     true,
			},
			expectedError: "web auth token cannot be used when authentication is disabled",
		},
		{
			name: "runner auth token conflicts with skip auth",
			config: &ServeConfig{
				Host:            "localhost",
				Port:            8080,
				CompactRatio:    0.8,
				RunnerAuthToken: "runner-secret",
				SkipAuth:        true,
			},
			expectedError: "runner auth token cannot be used when authentication is disabled",
		},
		{
			name: "runner and web auth tokens must differ",
			config: &ServeConfig{
				Host:            "localhost",
				Port:            8080,
				CompactRatio:    0.8,
				AuthToken:       "same-secret",
				RunnerAuthToken: "same-secret",
			},
			expectedError: "runner auth token must differ from web auth token",
		},
		{
			name: "invalid runner auth token",
			config: &ServeConfig{
				Host:            "localhost",
				Port:            8080,
				CompactRatio:    0.8,
				RunnerAuthToken: "runner token",
			},
			expectedError: "invalid runner auth token",
		},
		{
			name: "whitespace auth token",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 0.8,
				AuthToken:    "   ",
			},
			expectedError: "auth-token cannot be empty",
		},
		{
			name: "auth token with cookie-unsafe characters",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 0.8,
				AuthToken:    "secret;token",
			},
			expectedError: "auth-token can only contain letters, numbers, and URL-safe punctuation",
		},
		{
			name: "invalid cors origin",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 0.8,
				CORSOrigins:  []string{"https://example.com/app"},
			},
			expectedError: "invalid cors-origin",
		},
		{
			name: "removed control-plane cwd",
			config: &ServeConfig{
				Host:         "localhost",
				Port:         8080,
				CompactRatio: 0.8,
				CWD:          "/srv/kodelet",
			},
			expectedError: "serve --cwd is no longer supported",
		},
		{
			name: "debug address without host",
			config: &ServeConfig{
				Host:         "0.0.0.0",
				Port:         8080,
				CompactRatio: 0.8,
				Debug:        debugConfig{Address: ":6060"},
			},
			expectedError: "has no host",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateServeConfig(tt.config)

			if tt.expectedError != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestNewServeConfigUsesConventionalPort(t *testing.T) {
	config := NewServeConfig()
	assert.Equal(t, "localhost", config.Host)
	assert.Equal(t, 1428, config.Port)
	assert.NoError(t, validateServeConfig(config))
	assert.Equal(t, serveBaseURL("127.0.0.1", defaultServePort), defaultRunnerServer, "runner commands default to the conventional local server")
}

func TestListenServeExplainsOccupiedPort(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port
	_, err = listenServe("127.0.0.1", port, false)
	assert.EqualError(t, err, fmt.Sprintf("port %d on 127.0.0.1 is already in use; set serve.port in the configuration or pass --port (0 picks an available port)", port))
}

func TestLocalServerEndpointHostNamesBoundLoopback(t *testing.T) {
	assert.Equal(t, "::1", localServerEndpointHost("localhost", &net.TCPAddr{IP: net.IPv6loopback}))
	assert.Equal(t, "127.0.0.1", localServerEndpointHost("127.0.0.1", &net.TCPAddr{IP: net.IPv4zero}), "wildcard listeners keep the loopback host")
}

func TestServeBaseURL(t *testing.T) {
	assert.Equal(t, "http://localhost:8080", serveBaseURL("localhost", 8080))
	assert.Equal(t, "http://localhost:8080", serveBaseURL("0.0.0.0", 8080))
	assert.Equal(t, "http://[::1]:8080", serveBaseURL("::1", 8080))
}

func TestServeURLWithToken(t *testing.T) {
	assert.Equal(t, "http://localhost:8080?token=abc123", localserver.URLWithToken("http://localhost:8080", "abc123"))
}

func TestResolveServeAuthModes(t *testing.T) {
	tests := []struct {
		name               string
		config             *ServeConfig
		expectedWebMode    controlplane.WebAuthMode
		expectedRunnerMode controlplane.RunnerAuthMode
		expectedError      string
	}{
		{
			name:               "legacy defaults",
			config:             NewServeConfig(),
			expectedWebMode:    controlplane.WebAuthModeToken,
			expectedRunnerMode: controlplane.RunnerAuthModeToken,
		},
		{
			name: "explicit modes are normalized",
			config: &ServeConfig{
				WebAuthMode:    " OIDC ",
				RunnerAuthMode: " Enrollment ",
			},
			expectedWebMode:    controlplane.WebAuthModeOIDC,
			expectedRunnerMode: controlplane.RunnerAuthModeEnrollment,
		},
		{
			name: "skip auth resolves both modes to none",
			config: &ServeConfig{
				SkipAuth: true,
			},
			expectedWebMode:    controlplane.WebAuthModeNone,
			expectedRunnerMode: controlplane.RunnerAuthModeNone,
		},
		{
			name: "skip auth permits explicit none modes",
			config: &ServeConfig{
				WebAuthMode:    controlplane.WebAuthModeNone,
				RunnerAuthMode: controlplane.RunnerAuthModeNone,
				SkipAuth:       true,
			},
			expectedWebMode:    controlplane.WebAuthModeNone,
			expectedRunnerMode: controlplane.RunnerAuthModeNone,
		},
		{
			name: "skip auth conflicts with web mode",
			config: &ServeConfig{
				WebAuthMode: controlplane.WebAuthModeOIDC,
				SkipAuth:    true,
			},
			expectedError: "disabled authentication conflicts with a non-none web authentication mode",
		},
		{
			name: "skip auth conflicts with runner mode",
			config: &ServeConfig{
				RunnerAuthMode: controlplane.RunnerAuthModeEnrollment,
				SkipAuth:       true,
			},
			expectedError: "disabled authentication conflicts with a non-none runner authentication mode",
		},
		{
			name: "invalid web mode",
			config: &ServeConfig{
				WebAuthMode: "password",
			},
			expectedError: "invalid web authentication mode",
		},
		{
			name: "hybrid runner mode is unsupported",
			config: &ServeConfig{
				RunnerAuthMode: "hybrid",
			},
			expectedError: "invalid runner authentication mode",
		},
		{
			name: "invalid runner mode",
			config: &ServeConfig{
				RunnerAuthMode: "password",
			},
			expectedError: "invalid runner authentication mode",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			webMode, runnerMode, err := resolveServeAuthModes(tt.config)
			if tt.expectedError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedError)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.expectedWebMode, webMode)
			assert.Equal(t, tt.expectedRunnerMode, runnerMode)
		})
	}
}

func TestValidateServeAuthConfig(t *testing.T) {
	t.Run("OIDC configuration is valid", func(t *testing.T) {
		config := newValidOIDCServeConfig(t)
		config.AuthToken = "compat-admin-token"

		assert.NoError(t, validateServeConfig(config))
	})

	tests := []struct {
		name          string
		configure     func(*ServeConfig)
		expectedError string
	}{
		{
			name: "web token conflicts with none mode",
			configure: func(config *ServeConfig) {
				config.WebAuthMode = controlplane.WebAuthModeNone
				config.AuthToken = "web-token"
			},
			expectedError: "web auth token cannot be used when web authentication mode is none",
		},
		{
			name: "runner token conflicts with none mode",
			configure: func(config *ServeConfig) {
				config.RunnerAuthMode = controlplane.RunnerAuthModeNone
				config.RunnerAuthToken = "runner-token"
			},
			expectedError: "runner auth token cannot be used when runner authentication mode is none",
		},
		{
			name: "runner token requires token accepting mode",
			configure: func(config *ServeConfig) {
				config.RunnerAuthMode = controlplane.RunnerAuthModeEnrollment
				config.RunnerAuthToken = "runner-token"
			},
			expectedError: "runner auth token requires runner authentication mode token",
		},
		{
			name: "enrollment requires web authentication",
			configure: func(config *ServeConfig) {
				config.WebAuthMode = controlplane.WebAuthModeNone
				config.RunnerAuthMode = controlplane.RunnerAuthModeEnrollment
			},
			expectedError: "runner enrollment requires web authentication",
		},
		{
			name: "OIDC requires secret file",
			configure: func(config *ServeConfig) {
				config.WebAuthMode = controlplane.WebAuthModeOIDC
			},
			expectedError: "OIDC client secret file is required",
		},
		{
			name: "OIDC requires issuer",
			configure: func(config *ServeConfig) {
				configureValidOIDC(config, writeOIDCSecretFile(t, "secret"))
				config.OIDC.IssuerURL = ""
			},
			expectedError: "OIDC issuer URL is required",
		},
		{
			name: "OIDC issuer requires TLS away from loopback",
			configure: func(config *ServeConfig) {
				configureValidOIDC(config, writeOIDCSecretFile(t, "secret"))
				config.OIDC.IssuerURL = "http://issuer.example.com"
			},
			expectedError: "OIDC issuer URL must use https except on loopback hosts",
		},
		{
			name: "OIDC redirect uses fixed callback path",
			configure: func(config *ServeConfig) {
				configureValidOIDC(config, writeOIDCSecretFile(t, "secret"))
				config.OIDC.RedirectURL = "http://localhost:8080/different/callback"
			},
			expectedError: "OIDC redirect URL path must be /auth/oidc/callback",
		},
		{
			name: "OIDC session duration must be positive",
			configure: func(config *ServeConfig) {
				configureValidOIDC(config, writeOIDCSecretFile(t, "secret"))
				config.OIDC.SessionDuration = 0
			},
			expectedError: "OIDC session duration must be greater than zero",
		},
		{
			name: "OIDC CLI session duration cannot be zero",
			configure: func(config *ServeConfig) {
				configureValidOIDC(config, writeOIDCSecretFile(t, "secret"))
				config.OIDC.CLISessionDuration = 0
			},
			expectedError: "OIDC CLI session duration must be greater than zero",
		},
		{
			name: "OIDC CLI session duration cannot be negative",
			configure: func(config *ServeConfig) {
				configureValidOIDC(config, writeOIDCSecretFile(t, "secret"))
				config.OIDC.CLISessionDuration = -time.Hour
			},
			expectedError: "OIDC CLI session duration must be greater than zero",
		},
		{
			name: "OIDC enrollment requires an approver",
			configure: func(config *ServeConfig) {
				configureValidOIDC(config, writeOIDCSecretFile(t, "secret"))
				config.RunnerAuthMode = controlplane.RunnerAuthModeEnrollment
				config.OIDC.RunnerAdminEmails = nil
			},
			expectedError: "requires a runner-admin/admin email",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := NewServeConfig()
			tt.configure(config)

			err := validateServeConfig(config)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.expectedError)
		})
	}
}

func TestBuildControlPlaneServerConfigAuthResolution(t *testing.T) {
	t.Run("legacy defaults generate separate tokens", func(t *testing.T) {
		serverConfig, err := buildControlPlaneServerConfig(NewServeConfig())
		require.NoError(t, err)

		assert.Equal(t, controlplane.WebAuthModeToken, serverConfig.WebAuthMode)
		assert.Equal(t, controlplane.RunnerAuthModeToken, serverConfig.RunnerAuthMode)
		assert.NotEmpty(t, serverConfig.AuthToken)
		assert.NotEmpty(t, serverConfig.RunnerAuthToken)
		assert.NotEqual(t, serverConfig.AuthToken, serverConfig.RunnerAuthToken)
	})

	t.Run("OIDC does not generate a web token", func(t *testing.T) {
		for _, test := range []struct {
			host       string
			localToken bool
		}{
			{"localhost", true},
			{"0.0.0.0", true},
			{"192.0.2.1", false},
		} {
			t.Run(test.host, func(t *testing.T) {
				config := newValidOIDCServeConfig(t)
				config.Host = test.host

				serverConfig, err := buildControlPlaneServerConfig(config)
				require.NoError(t, err)

				assert.Equal(t, controlplane.WebAuthModeOIDC, serverConfig.WebAuthMode)
				assert.Empty(t, serverConfig.AuthToken)
				assert.Equal(t, "client-secret", serverConfig.OIDC.ClientSecret)
				if test.localToken {
					assert.NotEmpty(t, serverConfig.LocalAuthToken)
				} else {
					assert.Empty(t, serverConfig.LocalAuthToken)
				}
			})
		}
	})

	t.Run("OIDC preserves an admin compatibility token", func(t *testing.T) {
		config := newValidOIDCServeConfig(t)
		config.AuthToken = "compat-admin-token"

		serverConfig, err := buildControlPlaneServerConfig(config)
		require.NoError(t, err)

		assert.Equal(t, "compat-admin-token", serverConfig.AuthToken)
	})

	t.Run("enrollment does not generate a runner token", func(t *testing.T) {
		config := NewServeConfig()
		config.RunnerAuthMode = controlplane.RunnerAuthModeEnrollment

		serverConfig, err := buildControlPlaneServerConfig(config)
		require.NoError(t, err)

		assert.Equal(t, controlplane.WebAuthModeToken, serverConfig.WebAuthMode)
		assert.NotEmpty(t, serverConfig.AuthToken)
		assert.Equal(t, controlplane.RunnerAuthModeEnrollment, serverConfig.RunnerAuthMode)
		assert.Empty(t, serverConfig.RunnerAuthToken)
	})

	t.Run("skip auth disables both token types", func(t *testing.T) {
		config := NewServeConfig()
		config.SkipAuth = true

		serverConfig, err := buildControlPlaneServerConfig(config)
		require.NoError(t, err)

		assert.Equal(t, controlplane.WebAuthModeNone, serverConfig.WebAuthMode)
		assert.Equal(t, controlplane.RunnerAuthModeNone, serverConfig.RunnerAuthMode)
		assert.Empty(t, serverConfig.AuthToken)
		assert.Empty(t, serverConfig.RunnerAuthToken)
	})
}

func TestBuildControlPlaneServerConfigPublicBaseURL(t *testing.T) {
	config := NewServeConfig()
	config.PublicBaseURL = " https://images.example.com/kodelet/ "
	serverConfig, err := buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	assert.Equal(t, "https://images.example.com/kodelet", serverConfig.PublicBaseURL)
	assert.Equal(t, config.Host, serverConfig.Host)
	assert.Equal(t, config.Port, serverConfig.Port)

	config.PublicBaseURL = "https://images.example.com?token=secret"
	_, err = buildControlPlaneServerConfig(config)
	require.ErrorContains(t, err, "public base URL")
}

func TestLoadOIDCClientSecret(t *testing.T) {
	t.Run("trims file contents", func(t *testing.T) {
		path := writeOIDCSecretFile(t, "  super-secret\n")

		secret, err := loadSecretFile(path, "OIDC client secret file")
		require.NoError(t, err)
		assert.Equal(t, "super-secret", secret)
	})

	t.Run("rejects empty file", func(t *testing.T) {
		path := writeOIDCSecretFile(t, " \n\t")

		secret, err := loadSecretFile(path, "OIDC client secret file")
		assert.Empty(t, secret)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is empty")
	})

	t.Run("rejects unreadable file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing-secret")

		secret, err := loadSecretFile(path, "OIDC client secret file")
		assert.Empty(t, secret)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read OIDC client secret file")
		assert.NotContains(t, err.Error(), "super-secret")
	})

	t.Run("rejects group-readable file", func(t *testing.T) {
		path := writeOIDCSecretFile(t, "super-secret")
		require.NoError(t, os.Chmod(path, 0o640))

		_, err := loadSecretFile(path, "OIDC client secret file")
		require.ErrorContains(t, err, "must not be accessible by group or other users")
	})
}

func TestIsSensitiveFlagName(t *testing.T) {
	assert.True(t, isSensitiveFlagName("auth-token"))
	assert.True(t, isSensitiveFlagName("api-key"))
	assert.True(t, isSensitiveFlagName("password"))
	assert.False(t, isSensitiveFlagName("host"))
}

func TestGetServeConfigFromFlags_UsesConfiguredCompactRatio(t *testing.T) {
	originalSettings := viper.AllSettings()
	t.Cleanup(func() {
		viper.Reset()
		for key, value := range originalSettings {
			viper.Set(key, value)
		}
	})

	viper.Reset()
	setServeModelProfileForTest(t)
	viper.Set("compact_ratio", 0.65)
	viper.Set("profiles.work.compact_ratio", 0.9)

	cmd := newServeCommandForTest()

	config := getServeConfigFromFlags(cmd)
	require.NoError(t, config.ConfigError)
	assert.Equal(t, 0.65, config.CompactRatio)
	assert.Equal(t, defaultOIDCScopes, config.OIDC.Scopes)
	assert.Equal(t, defaultOIDCSessionDuration, config.OIDC.SessionDuration)
	assert.Equal(t, 14*24*time.Hour, config.OIDC.CLISessionDuration)
}

func TestGetServeConfigFromFlagsValidatesOptionalModelProfiles(t *testing.T) {
	const validProfiles = `
profiles:
  flair:
    provider: openai
    model: flair-model
`
	for _, test := range []struct {
		name, config, wantError string
	}{
		{"no model configuration", "", ""},
		{"missing selector", validProfiles, ""},
		{"extension-only selector", "profile: extension-model", ""},
		{"top-level model", "profile: flair\nmodel: removed-base-model\n" + validProfiles, "top-level model setting"},
		{"invalid unselected profile", "profile: flair\n" + validProfiles + "  invalid:\n    provider: openai\n", "model is required"},
	} {
		t.Run(test.name, func(t *testing.T) {
			previous := viper.AllSettings()
			viper.Reset()
			t.Cleanup(func() {
				viper.Reset()
				require.NoError(t, viper.MergeConfigMap(previous))
			})
			viper.SetConfigType("yaml")
			require.NoError(t, viper.ReadConfig(bytes.NewBufferString(test.config)))
			viper.Set("compact_ratio", 0.65)
			config := getServeConfigFromFlags(newServeCommandForTest())
			if test.wantError != "" {
				require.ErrorContains(t, config.ConfigError, test.wantError)
			} else {
				require.NoError(t, config.ConfigError)
				assert.Equal(t, 0.65, config.CompactRatio)
			}
		})
	}
}

func TestGetServeConfigFromFlags_UsesCommaSeparatedCORSOrigins(t *testing.T) {
	setServeModelProfileForTest(t)
	cmd := newServeCommandForTest()
	require.NoError(t, cmd.Flags().Set("cors-origins", "https://app.example.com,http://localhost:3000"))

	config := getServeConfigFromFlags(cmd)
	require.NoError(t, config.ConfigError)
	assert.Equal(t, []string{"https://app.example.com", "http://localhost:3000"}, config.CORSOrigins)
}

func TestServeEmbeddedRunnerConfiguration(t *testing.T) {
	workspace := t.TempDir()
	setTrustedServeConfigForTest(t, map[string]any{
		"embedded_runner":  true,
		"runner_workspace": workspace,
		"port":             0,
		"runner_settings":  map[string]any{"allowed_tools": []string{"file_read"}},
	})
	config := getServeConfigFromFlags(newServeCommandForTest())
	require.NoError(t, config.ConfigError)
	server, err := buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	require.NotNil(t, server.EmbeddedRunner)
	assert.Equal(t, workspace, server.EmbeddedRunner.Workspace)
	assert.Equal(t, 0, server.Port)
	assert.Equal(t, config.RunnerSettings, server.EmbeddedRunner.Settings)

	cmd := newServeCommandForTest()
	otherWorkspace := t.TempDir()
	require.NoError(t, cmd.Flags().Set("runner-workspace", otherWorkspace))
	server, err = buildControlPlaneServerConfig(getServeConfigFromFlags(cmd))
	require.NoError(t, err)
	assert.Equal(t, otherWorkspace, server.EmbeddedRunner.Workspace)

	cmd = newServeCommandForTest()
	require.NoError(t, cmd.Flags().Set("runner-workspace", ""))
	server, err = buildControlPlaneServerConfig(getServeConfigFromFlags(cmd))
	require.NoError(t, err)
	startupCWD, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, startupCWD, server.EmbeddedRunner.Workspace)

	cmd = newServeCommandForTest()
	require.NoError(t, cmd.Flags().Set("embedded-runner", "false"))
	config = getServeConfigFromFlags(cmd)
	server, err = buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	assert.Nil(t, server.EmbeddedRunner)

	cmd = newServeCommandForTest()
	require.NoError(t, cmd.Flags().Set("cwd", workspace))
	_, err = buildControlPlaneServerConfig(getServeConfigFromFlags(cmd))
	assert.ErrorContains(t, err, "--runner-workspace")
}

func TestServeDefaultsToEmbeddedWithoutLocalFallback(t *testing.T) {
	config := NewServeConfig()
	require.True(t, config.EmbeddedRunner)
	server, err := buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	require.NotNil(t, server.EmbeddedRunner)
	cwd, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, cwd, server.EmbeddedRunner.Workspace)

	config.EmbeddedRunner = false
	server, err = buildControlPlaneServerConfig(config)
	require.NoError(t, err)
	assert.Nil(t, server.EmbeddedRunner)
	config.CWD = cwd
	_, err = buildControlPlaneServerConfig(config)
	require.ErrorContains(t, err, "--runner-workspace")
}

func TestServeIgnoresDeprecatedWorkspaceSetting(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		for _, legacyValue := range []bool{true, false} {
			for _, flag := range []string{"", "--disable-control-plane-workspace", "--disable-control-plane-workspace=true", "--disable-control-plane-workspace=false"} {
				name := "embedded=" + strconv.FormatBool(enabled) + "/yaml=" + strconv.FormatBool(legacyValue) + "/" + flag
				t.Run(name, func(t *testing.T) {
					workspace := t.TempDir()
					setTrustedServeConfigForTest(t, map[string]any{
						"disable_control_plane_workspace": legacyValue,
						"runner_workspace":                workspace,
					})
					cmd := newServeCommandForTest()
					if !enabled {
						require.NoError(t, cmd.Flags().Set("embedded-runner", "false"))
					}
					if flag != "" {
						require.NoError(t, cmd.ParseFlags([]string{flag}))
					}

					config := getServeConfigFromFlags(cmd)
					require.NoError(t, config.ConfigError)
					assert.Equal(t, enabled, config.EmbeddedRunner)
					assert.Equal(t, legacyValue, viper.Get("serve.disable_control_plane_workspace"))
					server, err := buildControlPlaneServerConfig(config)
					require.NoError(t, err)
					if enabled {
						require.NotNil(t, server.EmbeddedRunner)
						assert.Equal(t, workspace, server.EmbeddedRunner.Workspace)
					} else {
						assert.Nil(t, server.EmbeddedRunner)
					}
				})
			}
		}
	}
}

func TestGetServeConfigFromFlags_UsesTrustedYAMLSettings(t *testing.T) {
	setTrustedServeConfigForTest(t, map[string]any{
		"host":                            "127.0.0.1",
		"port":                            8443,
		"public_base_url":                 " https://images.example.com/kodelet ",
		"cwd":                             " /srv/kodelet ",
		"web_auth_mode":                   "oidc",
		"runner_auth_mode":                "enrollment",
		"auth_token":                      "compat-token",
		"disable_control_plane_workspace": false,
		"cors_origins":                    []string{"https://app.example.com"},
		"oidc": map[string]any{
			"issuer":               "https://issuer.example.com",
			"client_id":            "kodelet",
			"client_secret_file":   " /run/secrets/kodelet-oidc ",
			"redirect_url":         "https://kodelet.example.com/auth/oidc/callback",
			"scopes":               []string{"openid", "profile", "email", "groups"},
			"allowed_emails":       []string{"user@example.com"},
			"allowed_domains":      []string{"example.com"},
			"admin_emails":         []string{"admin@example.com"},
			"terminal_emails":      []string{"terminal@example.com"},
			"runner_admin_emails":  []string{"runners@example.com"},
			"allow_any_user":       true,
			"session_duration":     "24h",
			"cli_session_duration": "168h",
		},
	})

	config := getServeConfigFromFlags(newServeCommandForTest())
	require.NoError(t, config.ConfigError)
	assert.Equal(t, "127.0.0.1", config.Host)
	assert.Equal(t, 8443, config.Port)
	assert.Equal(t, "https://images.example.com/kodelet", config.PublicBaseURL)
	assert.Equal(t, "/srv/kodelet", config.CWD)
	assert.Equal(t, controlplane.WebAuthModeOIDC, config.WebAuthMode)
	assert.Equal(t, controlplane.RunnerAuthModeEnrollment, config.RunnerAuthMode)
	assert.Equal(t, "compat-token", config.AuthToken)
	assert.Empty(t, config.RunnerAuthToken)
	assert.Equal(t, []string{"https://app.example.com"}, config.CORSOrigins)
	assert.Equal(t, "https://issuer.example.com", config.OIDC.IssuerURL)
	assert.Equal(t, "kodelet", config.OIDC.ClientID)
	assert.Equal(t, "/run/secrets/kodelet-oidc", config.OIDCClientSecretFile)
	assert.Equal(t, "https://kodelet.example.com/auth/oidc/callback", config.OIDC.RedirectURL)
	assert.Equal(t, []string{"openid", "profile", "email", "groups"}, config.OIDC.Scopes)
	assert.Equal(t, []string{"user@example.com"}, config.OIDC.AllowedEmails)
	assert.Equal(t, []string{"example.com"}, config.OIDC.AllowedDomains)
	assert.Equal(t, []string{"admin@example.com"}, config.OIDC.AdminEmails)
	assert.Equal(t, []string{"terminal@example.com"}, config.OIDC.TerminalEmails)
	assert.Equal(t, []string{"runners@example.com"}, config.OIDC.RunnerAdminEmails)
	assert.True(t, config.OIDC.AllowAnyUser)
	assert.Equal(t, 24*time.Hour, config.OIDC.SessionDuration)
	assert.Equal(t, 168*time.Hour, config.OIDC.CLISessionDuration)
}

func TestGetServeConfigFromFlags_UsesDebugConfig(t *testing.T) {
	setTrustedServeConfigForTest(t, map[string]any{})
	setDebugConfigForTest(t, true, "127.0.0.1:7070")

	config := getServeConfigFromFlags(newServeCommandForTest())
	require.NoError(t, config.ConfigError)
	assert.Equal(t, debugConfig{Address: "127.0.0.1:7070"}, config.Debug)
}

func TestGetServeConfigFromFlags_DoesNotUseServeEnvironmentVariables(t *testing.T) {
	setTrustedServeConfigForTest(t, map[string]any{
		"web_auth_mode":    "token",
		"runner_auth_mode": "token",
		"skip_auth":        false,
		"oidc": map[string]any{
			"issuer": "https://issuer.example.com",
		},
	})
	t.Setenv("KODELET_SERVE_WEB_AUTH_MODE", "none")
	t.Setenv("KODELET_SERVE_RUNNER_AUTH_MODE", "none")
	t.Setenv("KODELET_SERVE_SKIP_AUTH", "true")
	t.Setenv("KODELET_SERVE_OIDC_ISSUER", "https://environment.example.com")
	t.Setenv("KODELET_SERVE_EMBEDDED_RUNNER", "false")
	t.Setenv("KODELET_SERVE_RUNNER_WORKSPACE", "/untrusted/workspace")
	t.Setenv("KODELET_SERVE_PUBLIC_BASE_URL", "https://environment.example.com")

	config := getServeConfigFromFlags(newServeCommandForTest())

	require.NoError(t, config.ConfigError)
	assert.Equal(t, controlplane.WebAuthModeToken, config.WebAuthMode)
	assert.Equal(t, controlplane.RunnerAuthModeToken, config.RunnerAuthMode)
	assert.False(t, config.SkipAuth)
	assert.Equal(t, "https://issuer.example.com", config.OIDC.IssuerURL)
	assert.True(t, config.EmbeddedRunner)
	assert.Empty(t, config.RunnerWorkspace)
	assert.Empty(t, config.PublicBaseURL)
}

func TestGetServeConfigFromFlags_ExplicitFlagsOverrideTrustedYAML(t *testing.T) {
	setTrustedServeConfigForTest(t, map[string]any{
		"host":                            "127.0.0.1",
		"public_base_url":                 "https://yaml.example.com",
		"web_auth_mode":                   "token",
		"runner_auth_mode":                "token",
		"auth_token":                      "yaml-token",
		"disable_control_plane_workspace": true,
		"oidc": map[string]any{
			"issuer":               "https://yaml-issuer.example.com",
			"allow_any_user":       true,
			"session_duration":     "24h",
			"cli_session_duration": "168h",
		},
	})
	cmd := newServeCommandForTest()
	require.NoError(t, cmd.ParseFlags([]string{
		"--host=0.0.0.0",
		"--public-base-url=https://flag.example.com/kodelet",
		"--web-auth-mode=oidc",
		"--runner-auth-mode=none",
		"--auth-token=flag-token",
		"--disable-control-plane-workspace=false",
		"--oidc-issuer=https://flag-issuer.example.com",
		"--oidc-allow-any-user=false",
		"--oidc-cli-session-duration=72h",
	}))

	config := getServeConfigFromFlags(cmd)
	require.NoError(t, config.ConfigError)
	assert.Equal(t, "0.0.0.0", config.Host)
	assert.Equal(t, "https://flag.example.com/kodelet", config.PublicBaseURL)
	assert.Equal(t, controlplane.WebAuthModeOIDC, config.WebAuthMode)
	assert.Equal(t, controlplane.RunnerAuthModeNone, config.RunnerAuthMode)
	assert.Equal(t, "flag-token", config.AuthToken)
	assert.Equal(t, "https://flag-issuer.example.com", config.OIDC.IssuerURL)
	assert.False(t, config.OIDC.AllowAnyUser)
	assert.Equal(t, 24*time.Hour, config.OIDC.SessionDuration)
	assert.Equal(t, 72*time.Hour, config.OIDC.CLISessionDuration)
}

func TestGetServeConfigFromFlags_ExplicitEmptyFlagsOverrideTrustedYAML(t *testing.T) {
	setTrustedServeConfigForTest(t, map[string]any{
		"auth_token":      "yaml-token",
		"cors_origins":    []string{"https://app.example.com"},
		"public_base_url": "https://images.example.com",
		"oidc": map[string]any{
			"scopes": []string{"openid", "profile", "email"},
		},
	})
	cmd := newServeCommandForTest()
	require.NoError(t, cmd.ParseFlags([]string{
		"--auth-token=",
		"--cors-origins=",
		"--public-base-url=",
		"--oidc-scopes=",
	}))

	config := getServeConfigFromFlags(cmd)
	require.NoError(t, config.ConfigError)
	assert.Empty(t, config.AuthToken)
	assert.Empty(t, config.CORSOrigins)
	assert.Empty(t, config.PublicBaseURL)
	assert.Empty(t, config.OIDC.Scopes)
}

func TestGetServeConfigFromFlags_SkipAuthOverridesTrustedConfig(t *testing.T) {
	for _, test := range []struct {
		name           string
		web, runner    string
		configuredPort int
		flags          []string
		expectedHost   string
		expectedPort   int
	}{
		{"inherited tokens and explicit port", "token", "token", 8443, []string{"--skip-auth=true", "--port=9090"}, "127.0.0.1", 9090},
		{"OIDC host override retains configured port", "oidc", "enrollment", 8443, []string{"--skip-auth", "--host=0.0.0.0"}, "0.0.0.0", 8443},
		{"OIDC host and port overrides", "oidc", "enrollment", 8443, []string{"--skip-auth", "--host=0.0.0.0", "--port=9090"}, "0.0.0.0", 9090},
		{"OIDC host override retains default port", "oidc", "enrollment", 0, []string{"--skip-auth", "--host=0.0.0.0"}, "0.0.0.0", defaultServePort},
		{"compatible explicit auth flags", "token", "token", 8443, []string{"--skip-auth", "--web-auth-mode=none", "--runner-auth-mode=none", "--auth-token=", "--runner-auth-token="}, "127.0.0.1", 8443},
	} {
		t.Run(test.name, func(t *testing.T) {
			settings := map[string]any{
				"host":             "127.0.0.1",
				"web_auth_mode":    test.web,
				"runner_auth_mode": test.runner,
				"auth_token":       "yaml-token",
				"oidc": map[string]any{
					// A successful build proves disabled OIDC never reads this secret.
					"client_secret_file": filepath.Join(t.TempDir(), "missing-secret"),
				},
			}
			if test.configuredPort != 0 {
				settings["port"] = test.configuredPort
			}
			if test.runner == "token" {
				settings["runner_auth_token"] = "yaml-runner-token"
			}
			setTrustedServeConfigForTest(t, settings)
			cmd := newServeCommandForTest()
			require.NoError(t, cmd.ParseFlags(test.flags))

			config := getServeConfigFromFlags(cmd)
			require.NoError(t, config.ConfigError)
			assert.True(t, config.SkipAuth)
			serverConfig, err := buildControlPlaneServerConfig(config)
			require.NoError(t, err)
			assert.Equal(t, test.expectedHost, serverConfig.Host)
			assert.Equal(t, test.expectedPort, serverConfig.Port)
			assert.Equal(t, controlplane.WebAuthModeNone, serverConfig.WebAuthMode)
			assert.Equal(t, controlplane.RunnerAuthModeNone, serverConfig.RunnerAuthMode)
			assert.Empty(t, serverConfig.AuthToken)
			assert.Empty(t, serverConfig.RunnerAuthToken)
			assert.Empty(t, serverConfig.LocalAuthToken)
			assert.Equal(t, test.web, viper.GetString("serve.web_auth_mode"))
			assert.Equal(t, "yaml-token", viper.GetString("serve.auth_token"))
		})
	}
}

func TestGetServeConfigFromFlags_ExplicitSkipAuthRejectsConflictingFlags(t *testing.T) {
	setTrustedServeConfigForTest(t, map[string]any{
		"web_auth_mode":     "token",
		"runner_auth_mode":  "token",
		"auth_token":        "yaml-token",
		"runner_auth_token": "yaml-runner-token",
	})
	for _, test := range []struct {
		flag, expectedError string
	}{
		{"--web-auth-mode=oidc", "disabled authentication conflicts with a non-none web authentication mode"},
		{"--runner-auth-mode=enrollment", "disabled authentication conflicts with a non-none runner authentication mode"},
		{"--auth-token=flag-token", "web auth token cannot be used when authentication is disabled"},
		{"--runner-auth-token=flag-token", "runner auth token cannot be used when authentication is disabled"},
	} {
		t.Run(test.flag, func(t *testing.T) {
			for _, flags := range [][]string{
				{"--skip-auth=true", test.flag},
				{test.flag, "--skip-auth=true"},
			} {
				cmd := newServeCommandForTest()
				require.NoError(t, cmd.ParseFlags(flags))
				config := getServeConfigFromFlags(cmd)
				require.NoError(t, config.ConfigError)
				assert.ErrorContains(t, validateServeConfig(config), test.expectedError, "flags: %v", flags)
			}
		})
	}
}

func TestGetServeConfigFromFlags_SkipAuthPreservesTrustedAuthenticationWithoutExplicitTrue(t *testing.T) {
	setTrustedServeConfigForTest(t, map[string]any{
		"skip_auth":         true,
		"web_auth_mode":     "token",
		"runner_auth_mode":  "token",
		"auth_token":        "yaml-token",
		"runner_auth_token": "yaml-runner-token",
	})
	for _, test := range []struct {
		name          string
		flags         []string
		expectedSkip  bool
		expectedError string
	}{
		{"inherited skip auth still conflicts", nil, true, "web auth token cannot be used when authentication is disabled"},
		{"explicit false overrides inherited true", []string{"--skip-auth=false"}, false, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := newServeCommandForTest()
			require.NoError(t, cmd.ParseFlags(test.flags))
			config := getServeConfigFromFlags(cmd)
			require.NoError(t, config.ConfigError)
			assert.Equal(t, test.expectedSkip, config.SkipAuth)
			assert.Equal(t, controlplane.WebAuthModeToken, config.WebAuthMode)
			assert.Equal(t, controlplane.RunnerAuthModeToken, config.RunnerAuthMode)
			assert.Equal(t, "yaml-token", config.AuthToken)
			assert.Equal(t, "yaml-runner-token", config.RunnerAuthToken)
			if test.expectedError != "" {
				assert.ErrorContains(t, validateServeConfig(config), test.expectedError)
			} else {
				assert.NoError(t, validateServeConfig(config))
			}
		})
	}
}

func TestGetServeConfigFromFlags_RejectsInvalidTrustedYAML(t *testing.T) {
	tests := []struct {
		name   string
		config map[string]any
	}{
		{
			name: "numeric skip auth",
			config: map[string]any{
				"skip_auth": 1,
			},
		},
		{
			name: "boolean auth token",
			config: map[string]any{
				"auth_token": true,
			},
		},
		{
			name: "scalar CORS origins",
			config: map[string]any{
				"cors_origins": "https://app.example.com",
			},
		},
		{
			name: "direct web plugin token",
			config: map[string]any{
				"web_plugin_services": map[string]any{
					"http": map[string]any{"notes": map[string]any{"token": "must-not-be-accepted"}},
				},
			},
		},
		{
			name: "direct OIDC client secret",
			config: map[string]any{
				"oidc": map[string]any{
					"client_secret": "must-not-be-accepted",
				},
			},
		},
		{
			name: "unknown serve setting",
			config: map[string]any{
				"skip_authentication": true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setTrustedServeConfigForTest(t, tt.config)

			cmd := newServeCommandForTest()
			require.NoError(t, cmd.ParseFlags([]string{"--skip-auth=true"}))
			config := getServeConfigFromFlags(cmd)
			require.ErrorContains(t, config.ConfigError, "failed to decode trusted serve configuration")
			assert.ErrorIs(t, validateServeConfig(config), config.ConfigError)
		})
	}
}

func TestGetServeConfigFromFlags_ParsesAuthenticationFlags(t *testing.T) {
	setServeModelProfileForTest(t)
	cmd := newServeCommandForTest()
	require.NoError(t, cmd.ParseFlags([]string{
		"--web-auth-mode=oidc",
		"--runner-auth-mode=enrollment",
		"--auth-token=compat-token",
		"--oidc-issuer=https://issuer.example.com",
		"--oidc-client-id=kodelet",
		"--oidc-client-secret-file=/run/secrets/kodelet-oidc",
		"--oidc-redirect-url=https://kodelet.example.com/auth/oidc/callback",
		"--oidc-scopes=openid,profile,email,groups",
		"--oidc-allowed-emails=user@example.com,second@example.com",
		"--oidc-allowed-domains=example.com,example.org",
		"--oidc-admin-emails=admin@example.com",
		"--oidc-terminal-emails=terminal@example.com",
		"--oidc-runner-admin-emails=runners@example.com",
		"--oidc-allow-any-user",
		"--oidc-session-duration=24h",
		"--disable-control-plane-workspace",
	}))

	config := getServeConfigFromFlags(cmd)
	require.NoError(t, config.ConfigError)
	assert.Equal(t, controlplane.WebAuthModeOIDC, config.WebAuthMode)
	assert.Equal(t, controlplane.RunnerAuthModeEnrollment, config.RunnerAuthMode)
	assert.Equal(t, "compat-token", config.AuthToken)
	assert.Empty(t, config.RunnerAuthToken)
	assert.Equal(t, "https://issuer.example.com", config.OIDC.IssuerURL)
	assert.Equal(t, "kodelet", config.OIDC.ClientID)
	assert.Equal(t, "/run/secrets/kodelet-oidc", config.OIDCClientSecretFile)
	assert.Empty(t, config.OIDC.ClientSecret)
	assert.Equal(t, "https://kodelet.example.com/auth/oidc/callback", config.OIDC.RedirectURL)
	assert.Equal(t, []string{"openid", "profile", "email", "groups"}, config.OIDC.Scopes)
	assert.Equal(t, []string{"user@example.com", "second@example.com"}, config.OIDC.AllowedEmails)
	assert.Equal(t, []string{"example.com", "example.org"}, config.OIDC.AllowedDomains)
	assert.Equal(t, []string{"admin@example.com"}, config.OIDC.AdminEmails)
	assert.Equal(t, []string{"terminal@example.com"}, config.OIDC.TerminalEmails)
	assert.Equal(t, []string{"runners@example.com"}, config.OIDC.RunnerAdminEmails)
	assert.True(t, config.OIDC.AllowAnyUser)
	assert.Equal(t, 24*time.Hour, config.OIDC.SessionDuration)
	assert.Nil(t, cmd.Flags().Lookup("oidc-client-secret"))
}

func newServeCommandForTest() *cobra.Command {
	cmd := &cobra.Command{Use: "serve"}
	addServeFlags(cmd, NewServeConfig())
	return cmd
}

func setTrustedServeConfigForTest(t *testing.T, config map[string]any) {
	t.Helper()
	setServeModelProfileForTest(t)
	previous := viper.Get("serve")
	wasSet := viper.IsSet("serve")
	viper.Set("serve", config)
	t.Cleanup(func() {
		if wasSet {
			viper.Set("serve", previous)
			return
		}
		viper.Set("serve", nil)
	})
}

func setServeModelProfileForTest(t *testing.T) {
	t.Helper()
	previousProfile := viper.Get("profile")
	previousProfiles := viper.Get("profiles")
	viper.Set("profile", "work")
	viper.Set("profiles", map[string]any{
		"work": map[string]any{"provider": "openai", "model": "gpt-4.1"},
	})
	t.Cleanup(func() {
		viper.Set("profile", previousProfile)
		viper.Set("profiles", previousProfiles)
	})
}

func newValidOIDCServeConfig(t *testing.T) *ServeConfig {
	t.Helper()
	config := NewServeConfig()
	configureValidOIDC(config, writeOIDCSecretFile(t, "client-secret"))
	return config
}

func configureValidOIDC(config *ServeConfig, clientSecretFile string) {
	config.WebAuthMode = controlplane.WebAuthModeOIDC
	config.RunnerAuthMode = controlplane.RunnerAuthModeNone
	config.OIDCClientSecretFile = clientSecretFile
	config.OIDC.IssuerURL = "https://issuer.example.com"
	config.OIDC.ClientID = "kodelet"
	config.OIDC.RedirectURL = "http://localhost:8080/auth/oidc/callback"
	config.OIDC.AllowAnyUser = true
	config.OIDC.RunnerAdminEmails = []string{"runner-admin@example.com"}
}

func writeOIDCSecretFile(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "oidc-client-secret")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}
