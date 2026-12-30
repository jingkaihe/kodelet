package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/jingkaihe/kodelet/pkg/binaries"
	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/jingkaihe/kodelet/pkg/controlplane"
	"github.com/jingkaihe/kodelet/pkg/db"
	"github.com/jingkaihe/kodelet/pkg/db/migrations"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/llm"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/presenter"
	runnerclient "github.com/jingkaihe/kodelet/pkg/runner/client"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/jingkaihe/kodelet/pkg/webui"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const (
	// defaultServePort is the conventional port for this user's Kodelet server,
	// so the Web UI and long-lived clients keep the same address across restarts.
	defaultServePort              = 1428
	defaultOIDCSessionDuration    = 12 * time.Hour
	defaultOIDCCLISessionDuration = 14 * 24 * time.Hour
)

var defaultOIDCScopes = []string{"openid", "profile", "email"}

type ServeConfig struct {
	Managed              bool
	Host                 string
	Port                 int
	PublicBaseURL        string
	CWD                  string
	CompactRatio         float64
	AuthToken            string
	RunnerAuthToken      string
	WebAuthMode          controlplane.WebAuthMode
	RunnerAuthMode       controlplane.RunnerAuthMode
	OIDC                 controlplane.OIDCConfig
	OIDCClientSecretFile string
	SkipAuth             bool
	EmbeddedRunner       bool
	BrowserEnabled       bool
	Browser              browser.Config
	WebPluginServices    webPluginServicesConfig
	TerminalMaxSessions  int
	RunnerWorkspace      string
	RunnerSettings       map[string]any
	CORSOrigins          []string
	Debug                debugConfig
	ConfigError          error
}

type trustedServeConfig struct {
	Host            *string                 `mapstructure:"host"`
	Port            *int                    `mapstructure:"port"`
	PublicBaseURL   *string                 `mapstructure:"public_base_url"`
	CWD             *string                 `mapstructure:"cwd"`
	AuthToken       *string                 `mapstructure:"auth_token"`
	RunnerAuthToken *string                 `mapstructure:"runner_auth_token"`
	WebAuthMode     *string                 `mapstructure:"web_auth_mode"`
	RunnerAuthMode  *string                 `mapstructure:"runner_auth_mode"`
	SkipAuth        *bool                   `mapstructure:"skip_auth"`
	EmbeddedRunner  *bool                   `mapstructure:"embedded_runner"`
	BrowserEnabled  *bool                   `mapstructure:"browser_enabled"`
	RunnerWorkspace *string                 `mapstructure:"runner_workspace"`
	RunnerSettings  map[string]any          `mapstructure:"runner_settings"`
	CORSOrigins     []string                `mapstructure:"cors_origins"`
	OIDC            *trustedServeOIDCConfig `mapstructure:"oidc"`

	WebPluginServices webPluginServicesConfig `mapstructure:"web_plugin_services"`
}

type webPluginServicesConfig struct {
	Enabled bool `mapstructure:"enabled"`
	HTTP    map[string]struct {
		URL       string `mapstructure:"url"`
		TokenFile string `mapstructure:"token_file"`
	} `mapstructure:"http"`
}

type trustedServeOIDCConfig struct {
	IssuerURL          *string        `mapstructure:"issuer"`
	ClientID           *string        `mapstructure:"client_id"`
	ClientSecretFile   *string        `mapstructure:"client_secret_file"`
	RedirectURL        *string        `mapstructure:"redirect_url"`
	Scopes             []string       `mapstructure:"scopes"`
	AllowedEmails      []string       `mapstructure:"allowed_emails"`
	AllowedDomains     []string       `mapstructure:"allowed_domains"`
	AdminEmails        []string       `mapstructure:"admin_emails"`
	TerminalEmails     []string       `mapstructure:"terminal_emails"`
	RunnerAdminEmails  []string       `mapstructure:"runner_admin_emails"`
	AllowAnyUser       *bool          `mapstructure:"allow_any_user"`
	SessionDuration    *time.Duration `mapstructure:"session_duration"`
	CLISessionDuration *time.Duration `mapstructure:"cli_session_duration"`
}

func NewServeConfig() *ServeConfig {
	return &ServeConfig{
		Host:           "localhost",
		Port:           defaultServePort,
		CWD:            "",
		CompactRatio:   llmtypes.DefaultCompactRatio,
		EmbeddedRunner: true,
		OIDC: controlplane.OIDCConfig{
			Scopes:             append([]string(nil), defaultOIDCScopes...),
			SessionDuration:    defaultOIDCSessionDuration,
			CLISessionDuration: defaultOIDCCLISessionDuration,
		},
	}
}

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Start the Kodelet server",
	Long: `Start the Kodelet server and Web UI on a loopback address. CLI commands and editor integrations connect to this server.

The server listens on port 1428 by default; set serve.port in the configuration or pass --port to change it (0 picks an available port). Startup fails if the port is in use. Run 'kodelet server url' to print (or open) the Web UI address for the local server.

A built-in runner provides file access and tools on this machine. Its default workspace is the startup directory; use --runner-workspace to choose another directory. Use --embedded-runner=false if you manage runners separately.

Separate client and runner tokens are generated unless authentication is configured.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if service, _ := cmd.Flags().GetBool("service"); service {
			return execLocalServerService(cmd.Context())
		}
		return runServeCommand(cmd.Context(), getServeConfigFromFlags(cmd))
	},
}

func init() {
	addServeFlags(serveCmd, NewServeConfig())
}

func addServeFlags(cmd *cobra.Command, defaults *ServeConfig) {
	cmd.Flags().Bool("managed", false, "Internal: run the managed local server")
	_ = cmd.Flags().MarkHidden("managed")
	cmd.Flags().Bool("service", false, "Internal: run the managed local server under the user's service manager")
	_ = cmd.Flags().MarkHidden("service")
	cmd.Flags().String("host", defaults.Host, "Host to bind the web server to")
	cmd.Flags().Int("port", defaults.Port, "Port to bind the web server to; 0 picks an available port")
	cmd.Flags().String(
		"public-base-url",
		defaults.PublicBaseURL,
		"Advertised HTTP(S) base URL for image links, including an optional reverse-proxy path prefix",
	)
	cmd.Flags().String("cwd", defaults.CWD, "Removed; use --runner-workspace for the embedded runner")
	cmd.Flags().String("web-auth-mode", string(defaults.WebAuthMode), "Web authentication mode: token, oidc, or none (default: token)")
	cmd.Flags().String("runner-auth-mode", string(defaults.RunnerAuthMode), "Runner authentication mode: token, enrollment, or none (default: token)")
	cmd.Flags().String("auth-token", defaults.AuthToken, "Web UI token; generated in token mode, or used as an admin compatibility credential in OIDC mode")
	cmd.Flags().String("runner-auth-token", defaults.RunnerAuthToken, "Runner registration token; generated in token mode")
	cmd.Flags().Bool("skip-auth", defaults.SkipAuth, "Compatibility shorthand for --web-auth-mode=none --runner-auth-mode=none")
	cmd.Flags().Bool("disable-control-plane-workspace", true, "Deprecated and ignored; use --embedded-runner=false to run without a built-in runner")
	cmd.Flags().Bool("embedded-runner", defaults.EmbeddedRunner, "Run tools and access files on this machine using a built-in runner")
	cmd.Flags().Bool("browser-enabled", defaults.BrowserEnabled, "Allow runner browser sessions and tools for users with terminal access (requires a browser-enabled runner)")
	addRunnerBrowserFlags(cmd)
	cmd.Flags().String("runner-workspace", defaults.RunnerWorkspace, "Default working directory for the built-in runner (default: startup directory)")
	cmd.Flags().String("oidc-issuer", defaults.OIDC.IssuerURL, "OIDC issuer URL")
	cmd.Flags().String("oidc-client-id", defaults.OIDC.ClientID, "OIDC client ID")
	cmd.Flags().String("oidc-client-secret-file", defaults.OIDCClientSecretFile, "Path to a file containing the OIDC client secret")
	cmd.Flags().String("oidc-redirect-url", defaults.OIDC.RedirectURL, fmt.Sprintf("OIDC redirect URL; its path must be %s", controlplane.OIDCCallbackPath))
	cmd.Flags().StringSlice("oidc-scopes", defaults.OIDC.Scopes, "OIDC scopes (comma-separated or repeated)")
	cmd.Flags().StringSlice("oidc-allowed-emails", defaults.OIDC.AllowedEmails, "Email addresses allowed to sign in with OIDC (comma-separated or repeated)")
	cmd.Flags().StringSlice("oidc-allowed-domains", defaults.OIDC.AllowedDomains, "Email domains allowed to sign in with OIDC (comma-separated or repeated)")
	cmd.Flags().StringSlice("oidc-admin-emails", defaults.OIDC.AdminEmails, "OIDC email addresses granted the admin role (comma-separated or repeated)")
	cmd.Flags().StringSlice("oidc-terminal-emails", defaults.OIDC.TerminalEmails, "OIDC email addresses granted terminal access (comma-separated or repeated)")
	cmd.Flags().StringSlice("oidc-runner-admin-emails", defaults.OIDC.RunnerAdminEmails, "OIDC email addresses allowed to administer runners (comma-separated or repeated)")
	cmd.Flags().Bool("oidc-allow-any-user", defaults.OIDC.AllowAnyUser, "Allow any verified OIDC user to sign in")
	cmd.Flags().Duration("oidc-session-duration", defaults.OIDC.SessionDuration, "OIDC web session duration")
	cmd.Flags().Duration("oidc-cli-session-duration", defaults.OIDC.CLISessionDuration, "OIDC CLI sign-in hard lifetime; token refresh never extends it")
	cmd.Flags().StringSlice("cors-origins", defaults.CORSOrigins, "Additional allowed CORS origins for browser clients (comma-separated or repeated); loopback origins are always allowed")
	addDebugFlags(cmd)
}

func getServeConfigFromFlags(cmd *cobra.Command) *ServeConfig {
	config := NewServeConfig()
	config.Managed, _ = cmd.Flags().GetBool("managed")
	if err := applyTrustedServeConfig(config); err != nil {
		config.ConfigError = err
	}

	if host, err := cmd.Flags().GetString("host"); err == nil && cmd.Flags().Changed("host") {
		config.Host = host
	}
	if port, err := cmd.Flags().GetInt("port"); err == nil && cmd.Flags().Changed("port") {
		config.Port = port
	}
	if publicBaseURL, err := cmd.Flags().GetString("public-base-url"); err == nil && cmd.Flags().Changed("public-base-url") {
		config.PublicBaseURL = strings.TrimSpace(publicBaseURL)
	}
	if cwd, err := cmd.Flags().GetString("cwd"); err == nil && cmd.Flags().Changed("cwd") {
		config.CWD = strings.TrimSpace(cwd)
	}
	if skipAuth, err := cmd.Flags().GetBool("skip-auth"); err == nil && cmd.Flags().Changed("skip-auth") {
		config.SkipAuth = skipAuth
		if skipAuth {
			// Override inherited authentication, but retain explicit auth flags below
			// so contradictory CLI options still fail validation.
			config.WebAuthMode = controlplane.WebAuthModeNone
			config.RunnerAuthMode = controlplane.RunnerAuthModeNone
			config.AuthToken = ""
			config.RunnerAuthToken = ""
		}
	}
	if webAuthMode, err := cmd.Flags().GetString("web-auth-mode"); err == nil && cmd.Flags().Changed("web-auth-mode") {
		config.WebAuthMode = controlplane.WebAuthMode(webAuthMode)
	}
	if runnerAuthMode, err := cmd.Flags().GetString("runner-auth-mode"); err == nil && cmd.Flags().Changed("runner-auth-mode") {
		config.RunnerAuthMode = controlplane.RunnerAuthMode(runnerAuthMode)
	}
	if authToken, err := cmd.Flags().GetString("auth-token"); err == nil && cmd.Flags().Changed("auth-token") {
		config.AuthToken = authToken
	}
	if runnerAuthToken, err := cmd.Flags().GetString("runner-auth-token"); err == nil && cmd.Flags().Changed("runner-auth-token") {
		config.RunnerAuthToken = runnerAuthToken
	}
	if embeddedRunner, err := cmd.Flags().GetBool("embedded-runner"); err == nil && cmd.Flags().Changed("embedded-runner") {
		config.EmbeddedRunner = embeddedRunner
	}
	if enabled, err := cmd.Flags().GetBool("browser-enabled"); err == nil && cmd.Flags().Changed("browser-enabled") {
		config.BrowserEnabled = enabled
	}
	if runnerWorkspace, err := cmd.Flags().GetString("runner-workspace"); err == nil && cmd.Flags().Changed("runner-workspace") {
		config.RunnerWorkspace = strings.TrimSpace(runnerWorkspace)
	}
	if oidcIssuer, err := cmd.Flags().GetString("oidc-issuer"); err == nil && cmd.Flags().Changed("oidc-issuer") {
		config.OIDC.IssuerURL = oidcIssuer
	}
	if oidcClientID, err := cmd.Flags().GetString("oidc-client-id"); err == nil && cmd.Flags().Changed("oidc-client-id") {
		config.OIDC.ClientID = oidcClientID
	}
	if oidcClientSecretFile, err := cmd.Flags().GetString("oidc-client-secret-file"); err == nil && cmd.Flags().Changed("oidc-client-secret-file") {
		config.OIDCClientSecretFile = strings.TrimSpace(oidcClientSecretFile)
	}
	if oidcRedirectURL, err := cmd.Flags().GetString("oidc-redirect-url"); err == nil && cmd.Flags().Changed("oidc-redirect-url") {
		config.OIDC.RedirectURL = oidcRedirectURL
	}
	if oidcScopes, err := cmd.Flags().GetStringSlice("oidc-scopes"); err == nil && cmd.Flags().Changed("oidc-scopes") {
		config.OIDC.Scopes = oidcScopes
	}
	if oidcAllowedEmails, err := cmd.Flags().GetStringSlice("oidc-allowed-emails"); err == nil && cmd.Flags().Changed("oidc-allowed-emails") {
		config.OIDC.AllowedEmails = oidcAllowedEmails
	}
	if oidcAllowedDomains, err := cmd.Flags().GetStringSlice("oidc-allowed-domains"); err == nil && cmd.Flags().Changed("oidc-allowed-domains") {
		config.OIDC.AllowedDomains = oidcAllowedDomains
	}
	if oidcAdminEmails, err := cmd.Flags().GetStringSlice("oidc-admin-emails"); err == nil && cmd.Flags().Changed("oidc-admin-emails") {
		config.OIDC.AdminEmails = oidcAdminEmails
	}
	if oidcTerminalEmails, err := cmd.Flags().GetStringSlice("oidc-terminal-emails"); err == nil && cmd.Flags().Changed("oidc-terminal-emails") {
		config.OIDC.TerminalEmails = oidcTerminalEmails
	}
	if oidcRunnerAdminEmails, err := cmd.Flags().GetStringSlice("oidc-runner-admin-emails"); err == nil && cmd.Flags().Changed("oidc-runner-admin-emails") {
		config.OIDC.RunnerAdminEmails = oidcRunnerAdminEmails
	}
	if oidcAllowAnyUser, err := cmd.Flags().GetBool("oidc-allow-any-user"); err == nil && cmd.Flags().Changed("oidc-allow-any-user") {
		config.OIDC.AllowAnyUser = oidcAllowAnyUser
	}
	if oidcSessionDuration, err := cmd.Flags().GetDuration("oidc-session-duration"); err == nil && cmd.Flags().Changed("oidc-session-duration") {
		config.OIDC.SessionDuration = oidcSessionDuration
	}
	if oidcCLISessionDuration, err := cmd.Flags().GetDuration("oidc-cli-session-duration"); err == nil && cmd.Flags().Changed("oidc-cli-session-duration") {
		config.OIDC.CLISessionDuration = oidcCLISessionDuration
	}
	if corsOrigins, err := cmd.Flags().GetStringSlice("cors-origins"); err == nil && cmd.Flags().Changed("cors-origins") {
		config.CORSOrigins = corsOrigins
	}
	config.Debug = resolveDebugConfig(cmd)
	if config.EmbeddedRunner {
		browserConfig, err := runnerBrowserConfigFromFlags(cmd)
		config.Browser = browserConfig
		if err != nil && config.ConfigError == nil {
			config.ConfigError = err
		}
		terminalMaxSessions, err := runnerTerminalMaxSessionsFromConfig()
		config.TerminalMaxSessions = terminalMaxSessions
		if err != nil && config.ConfigError == nil {
			config.ConfigError = err
		}
	}
	llmConfig, err := llm.GetConfigFromViperWithoutProfile()
	if err == nil {
		err = llm.ValidateModelProfiles()
	}
	if err != nil {
		if config.ConfigError == nil {
			config.ConfigError = err
		}
	} else {
		config.CompactRatio = llmConfig.CompactRatio
	}

	return config
}

func applyTrustedServeConfig(config *ServeConfig) error {
	var trusted trustedServeConfig
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:           &trusted,
		TagName:          "mapstructure",
		WeaklyTypedInput: false,
		ErrorUnused:      true,
		DecodeHook:       mapstructure.StringToTimeDurationHookFunc(),
	})
	if err != nil {
		return errors.Wrap(err, "failed to initialize trusted serve configuration decoder")
	}
	settings := viper.Get("serve")
	if values, ok := settings.(map[string]any); ok {
		// Accept the deprecated no-op key without mutating trusted settings.
		values = maps.Clone(values)
		delete(values, "disable_control_plane_workspace")
		settings = values
	}
	if err := decoder.Decode(settings); err != nil {
		return errors.Wrap(err, "failed to decode trusted serve configuration")
	}
	if trusted.Host != nil {
		config.Host = *trusted.Host
	}
	if trusted.Port != nil {
		config.Port = *trusted.Port
	}
	if trusted.PublicBaseURL != nil {
		config.PublicBaseURL = strings.TrimSpace(*trusted.PublicBaseURL)
	}
	if trusted.CWD != nil {
		config.CWD = strings.TrimSpace(*trusted.CWD)
	}
	if trusted.AuthToken != nil {
		config.AuthToken = *trusted.AuthToken
	}
	if trusted.RunnerAuthToken != nil {
		config.RunnerAuthToken = *trusted.RunnerAuthToken
	}
	if trusted.WebAuthMode != nil {
		config.WebAuthMode = controlplane.WebAuthMode(*trusted.WebAuthMode)
	}
	if trusted.RunnerAuthMode != nil {
		config.RunnerAuthMode = controlplane.RunnerAuthMode(*trusted.RunnerAuthMode)
	}
	if trusted.SkipAuth != nil {
		config.SkipAuth = *trusted.SkipAuth
	}
	if trusted.EmbeddedRunner != nil {
		config.EmbeddedRunner = *trusted.EmbeddedRunner
	}
	if trusted.BrowserEnabled != nil {
		config.BrowserEnabled = *trusted.BrowserEnabled
	}
	if trusted.RunnerWorkspace != nil {
		config.RunnerWorkspace = strings.TrimSpace(*trusted.RunnerWorkspace)
	}
	config.RunnerSettings = trusted.RunnerSettings
	config.WebPluginServices = trusted.WebPluginServices
	if trusted.CORSOrigins != nil {
		config.CORSOrigins = trusted.CORSOrigins
	}
	if trusted.OIDC == nil {
		return nil
	}
	if trusted.OIDC.IssuerURL != nil {
		config.OIDC.IssuerURL = *trusted.OIDC.IssuerURL
	}
	if trusted.OIDC.ClientID != nil {
		config.OIDC.ClientID = *trusted.OIDC.ClientID
	}
	if trusted.OIDC.ClientSecretFile != nil {
		config.OIDCClientSecretFile = strings.TrimSpace(*trusted.OIDC.ClientSecretFile)
	}
	if trusted.OIDC.RedirectURL != nil {
		config.OIDC.RedirectURL = *trusted.OIDC.RedirectURL
	}
	if trusted.OIDC.Scopes != nil {
		config.OIDC.Scopes = trusted.OIDC.Scopes
	}
	if trusted.OIDC.AllowedEmails != nil {
		config.OIDC.AllowedEmails = trusted.OIDC.AllowedEmails
	}
	if trusted.OIDC.AllowedDomains != nil {
		config.OIDC.AllowedDomains = trusted.OIDC.AllowedDomains
	}
	if trusted.OIDC.AdminEmails != nil {
		config.OIDC.AdminEmails = trusted.OIDC.AdminEmails
	}
	if trusted.OIDC.TerminalEmails != nil {
		config.OIDC.TerminalEmails = trusted.OIDC.TerminalEmails
	}
	if trusted.OIDC.RunnerAdminEmails != nil {
		config.OIDC.RunnerAdminEmails = trusted.OIDC.RunnerAdminEmails
	}
	if trusted.OIDC.AllowAnyUser != nil {
		config.OIDC.AllowAnyUser = *trusted.OIDC.AllowAnyUser
	}
	if trusted.OIDC.SessionDuration != nil {
		config.OIDC.SessionDuration = *trusted.OIDC.SessionDuration
	}
	if trusted.OIDC.CLISessionDuration != nil {
		config.OIDC.CLISessionDuration = *trusted.OIDC.CLISessionDuration
	}
	return nil
}

func validateServeConfig(config *ServeConfig) error {
	if config == nil {
		return errors.New("server configuration is required")
	}
	if config.ConfigError != nil {
		return config.ConfigError
	}
	if _, err := controlplane.NormalizePublicBaseURL(config.PublicBaseURL); err != nil {
		return err
	}

	if config.Host == "" {
		return errors.New("host cannot be empty")
	}

	if config.Host != "localhost" && config.Host != "0.0.0.0" {
		if ip := net.ParseIP(config.Host); ip == nil {
			if strings.Contains(config.Host, " ") || strings.Contains(config.Host, ":") {
				return fmt.Errorf("invalid host: %s", config.Host)
			}
		}
	}

	if config.Port < 0 || config.Port > 65535 {
		return errors.Errorf("port must be between 0 and 65535, got %d", config.Port)
	}

	if config.Port > 0 && config.Port < 1024 {
		logger.G(context.Background()).WithField("port", config.Port).Warn("using privileged port (< 1024) may require elevated permissions")
	}

	if config.CompactRatio <= 0.0 || config.CompactRatio > 1.0 {
		return errors.New("compact-ratio must be greater than 0.0 and less than or equal to 1.0")
	}
	if strings.TrimSpace(config.CWD) != "" {
		return errors.New("serve --cwd is no longer supported; use --runner-workspace to set the default working directory")
	}

	webAuthMode, runnerAuthMode, err := resolveServeAuthModes(config)
	if err != nil {
		return err
	}

	if err := controlplane.ValidateAuthToken(config.AuthToken); err != nil {
		return err
	}
	if err := controlplane.ValidateAuthToken(config.RunnerAuthToken); err != nil {
		return errors.Wrap(err, "invalid runner auth token")
	}
	if config.AuthToken != "" && config.RunnerAuthToken != "" && config.AuthToken == config.RunnerAuthToken {
		return errors.New("runner auth token must differ from web auth token")
	}
	if webAuthMode == controlplane.WebAuthModeNone && config.AuthToken != "" {
		return errors.New("web auth token cannot be used when web authentication mode is none")
	}
	if runnerAuthMode == controlplane.RunnerAuthModeNone && config.RunnerAuthToken != "" {
		return errors.New("runner auth token cannot be used when runner authentication mode is none")
	}
	if runnerAuthMode == controlplane.RunnerAuthModeEnrollment && config.RunnerAuthToken != "" {
		return errors.New("runner auth token requires runner authentication mode token")
	}
	if runnerAuthMode == controlplane.RunnerAuthModeEnrollment && webAuthMode == controlplane.WebAuthModeNone {
		return errors.New("runner enrollment requires web authentication")
	}
	if webAuthMode == controlplane.WebAuthModeOIDC {
		if strings.TrimSpace(config.OIDCClientSecretFile) == "" {
			return errors.New("OIDC client secret file is required when web authentication mode is oidc")
		}
		if config.OIDC.SessionDuration <= 0 {
			return errors.New("OIDC session duration must be greater than zero")
		}
		if config.OIDC.CLISessionDuration <= 0 {
			return errors.New("OIDC CLI session duration must be greater than zero")
		}

		oidcConfig := config.OIDC
		oidcConfig.ClientSecret = "loaded-from-file"
		if err := oidcConfig.Validate(); err != nil {
			return errors.Wrap(err, "invalid OIDC configuration")
		}
		if runnerAuthMode == controlplane.RunnerAuthModeEnrollment && config.AuthToken == "" && len(oidcConfig.AdminEmails) == 0 && len(oidcConfig.RunnerAdminEmails) == 0 {
			return errors.New("OIDC runner enrollment requires a runner-admin/admin email or an administrative compatibility token")
		}
	}

	if err := controlplane.ValidateCORSOrigins(config.CORSOrigins); err != nil {
		return err
	}
	if err := config.Debug.validate(); err != nil {
		return err
	}

	return nil
}

func resolveServeAuthModes(config *ServeConfig) (controlplane.WebAuthMode, controlplane.RunnerAuthMode, error) {
	if config == nil {
		return "", "", errors.New("server configuration is required")
	}

	webAuthMode := controlplane.WebAuthMode(strings.ToLower(strings.TrimSpace(string(config.WebAuthMode))))
	runnerAuthMode := controlplane.RunnerAuthMode(strings.ToLower(strings.TrimSpace(string(config.RunnerAuthMode))))
	if config.SkipAuth {
		if config.AuthToken != "" {
			return "", "", errors.New("web auth token cannot be used when authentication is disabled")
		}
		if config.RunnerAuthToken != "" {
			return "", "", errors.New("runner auth token cannot be used when authentication is disabled")
		}
		if webAuthMode != "" && webAuthMode != controlplane.WebAuthModeNone {
			return "", "", errors.New("disabled authentication conflicts with a non-none web authentication mode")
		}
		if runnerAuthMode != "" && runnerAuthMode != controlplane.RunnerAuthModeNone {
			return "", "", errors.New("disabled authentication conflicts with a non-none runner authentication mode")
		}
		return controlplane.WebAuthModeNone, controlplane.RunnerAuthModeNone, nil
	}

	if webAuthMode == "" {
		webAuthMode = controlplane.WebAuthModeToken
	}
	switch webAuthMode {
	case controlplane.WebAuthModeToken, controlplane.WebAuthModeOIDC, controlplane.WebAuthModeNone:
	default:
		return "", "", errors.Errorf("invalid web authentication mode %q: must be token, oidc, or none", config.WebAuthMode)
	}

	if runnerAuthMode == "" {
		runnerAuthMode = controlplane.RunnerAuthModeToken
	}
	switch runnerAuthMode {
	case controlplane.RunnerAuthModeToken, controlplane.RunnerAuthModeEnrollment, controlplane.RunnerAuthModeNone:
	default:
		return "", "", errors.Errorf("invalid runner authentication mode %q: must be token, enrollment, or none", config.RunnerAuthMode)
	}

	return webAuthMode, runnerAuthMode, nil
}

func loadSecretFile(path, label string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.Errorf("%s path cannot be empty", label)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errors.Wrapf(err, "failed to read %s %q", label, path)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", errors.Wrapf(err, "failed to inspect %s %q", label, path)
	}
	if !info.Mode().IsRegular() {
		return "", errors.Errorf("%s %q must be a regular file", label, path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", errors.Errorf("%s %q must not be accessible by group or other users", label, path)
	}
	contents, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	if err != nil {
		return "", errors.Wrapf(err, "failed to read %s %q", label, path)
	}
	if len(contents) > 64*1024 {
		return "", errors.Errorf("%s %q exceeds 65536 bytes", label, path)
	}
	secret := strings.TrimSpace(string(contents))
	if secret == "" {
		return "", errors.Errorf("%s %q is empty", label, path)
	}
	return secret, nil
}

func (c webPluginServicesConfig) loadHTTP() (map[string]webplugins.HTTPService, error) {
	services := make(map[string]webplugins.HTTPService)
	if !c.Enabled {
		return services, nil
	}
	for name, entry := range c.HTTP {
		key := "serve.web_plugin_services.http." + name
		if err := webplugins.ValidateName(name); err != nil {
			return nil, errors.Wrap(err, key)
		}
		token, err := loadSecretFile(entry.TokenFile, key+".token_file")
		if err != nil {
			return nil, err
		}
		service, err := webplugins.NewHTTPService(strings.TrimSpace(entry.URL), token)
		if err != nil {
			return nil, errors.Wrap(err, key)
		}
		services[name] = service
	}
	return services, nil
}

func buildControlPlaneServerConfig(config *ServeConfig) (*controlplane.ServerConfig, error) {
	if err := validateServeConfig(config); err != nil {
		return nil, err
	}
	publicBaseURL, err := controlplane.NormalizePublicBaseURL(config.PublicBaseURL)
	if err != nil {
		return nil, err
	}

	webAuthMode, runnerAuthMode, err := resolveServeAuthModes(config)
	if err != nil {
		return nil, err
	}
	authToken := config.AuthToken
	runnerAuthToken := config.RunnerAuthToken
	if webAuthMode == controlplane.WebAuthModeToken && authToken == "" {
		authToken, err = controlplane.NewAuthToken()
		if err != nil {
			return nil, errors.Wrap(err, "failed to generate web auth token")
		}
	}
	if runnerAuthMode == controlplane.RunnerAuthModeToken && runnerAuthToken == "" {
		for runnerAuthToken == "" || runnerAuthToken == authToken {
			runnerAuthToken, err = controlplane.NewAuthToken()
			if err != nil {
				return nil, errors.Wrap(err, "failed to generate runner auth token")
			}
		}
	}

	var oidcConfig controlplane.OIDCConfig
	if webAuthMode == controlplane.WebAuthModeOIDC {
		oidcConfig = config.OIDC
		oidcConfig.ClientSecret, err = loadSecretFile(config.OIDCClientSecretFile, "OIDC client secret file")
		if err != nil {
			return nil, err
		}
	}

	httpServices, err := config.WebPluginServices.loadHTTP()
	if err != nil {
		return nil, err
	}
	resources, err := newResourceSettings(rootCmd.PersistentFlags())
	if err != nil {
		return nil, err
	}
	serverConfig := &controlplane.ServerConfig{
		Host:            config.Host,
		Port:            config.Port,
		PublicBaseURL:   publicBaseURL,
		CWD:             config.CWD,
		CompactRatio:    config.CompactRatio,
		AuthToken:       authToken,
		RunnerAuthToken: runnerAuthToken,
		WebAuthMode:     webAuthMode,
		RunnerAuthMode:  runnerAuthMode,
		BrowserEnabled:  config.BrowserEnabled,
		OIDC:            oidcConfig,
		CORSOrigins:     config.CORSOrigins,
		Extensions: func() (extensions.Config, error) {
			if err := resources.Refresh(); err != nil {
				return extensions.Config{}, err
			}
			settings, err := resources.Load()
			if err != nil {
				return extensions.Config{}, err
			}
			section, _ := settings["extensions"].(map[string]any)
			return extensions.LoadConfigFromSettings(section)
		},
		WebPluginServicesEnabled: config.WebPluginServices.Enabled,
		WebPluginHTTP:            httpServices,
	}
	if webAuthMode == controlplane.WebAuthModeOIDC && localServerHost(config.Host) != "" {
		// Same-host clients manage the daemon without an OIDC browser login.
		// This private credential is accepted only over loopback, never as a
		// browser cookie/query token or an external compatibility credential.
		serverConfig.LocalAuthToken, err = controlplane.NewAuthToken()
		if err != nil {
			return nil, errors.Wrap(err, "failed to generate local API token")
		}
	}
	if config.EmbeddedRunner {
		workspace := config.RunnerWorkspace
		if workspace == "" {
			workspace, err = os.Getwd()
			if err != nil {
				return nil, errors.Wrap(err, "failed to determine the built-in runner's working directory")
			}
		}
		loader, err := runnerclient.NewEmbeddedConfigLoader(viper.AllSettings(), config.RunnerSettings, resources.Load)
		if err != nil {
			return nil, errors.Wrap(err, "failed to load the built-in runner's settings")
		}
		serviceOptions := runnerclient.ServiceOptions{
			ProfileConfigLoader:     loader,
			RefreshResourceSettings: resources.Refresh,
			Browser:                 config.Browser,
			TerminalMaxSessions:     config.TerminalMaxSessions,
		}
		serverConfig.EmbeddedRunner = &controlplane.EmbeddedRunnerConfig{
			Workspace:      workspace,
			Settings:       config.RunnerSettings,
			ServiceOptions: serviceOptions,
		}
	}
	if err := serverConfig.Validate(); err != nil {
		return nil, errors.Wrap(err, "invalid resolved server configuration")
	}
	return serverConfig, nil
}

func runServeCommand(ctx context.Context, config *ServeConfig) error {
	if config != nil && config.Managed {
		if err := prepareLocalServeConfig(config); err != nil {
			return err
		}
	}
	serverConfig, err := buildControlPlaneServerConfig(config)
	if err != nil {
		return errors.Wrap(err, "invalid server configuration")
	}
	directory, err := localServerDirectory()
	if err != nil {
		return err
	}
	lock, err := tryLocalServerLock(directory, "server.lock")
	// Clients hold the lock briefly while checking for a server, which a
	// service manager may start at the same time.
	for deadline := time.Now().Add(5 * time.Second); err == nil && lock == nil && config.Managed && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
		lock, err = tryLocalServerLock(directory, "server.lock")
	}
	if err != nil {
		return err
	}
	if lock == nil {
		return errors.New("a Kodelet server already owns this state directory; use 'kodelet server status' or select a separate KODELET_BASE_PATH")
	}
	defer lock.Close()
	// A crashed process may have left discovery state. Only the new lock owner
	// may clear it; non-local deployments must not advertise a stale endpoint.
	for _, name := range []string{"connection.json", "client-token"} {
		if err := os.Remove(filepath.Join(directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.Wrap(err, "failed to clear stale local server state")
		}
	}
	listener, err := listenServe(serverConfig.Host, serverConfig.Port, config.Managed)
	if err != nil {
		return err
	}
	defer listener.Close()
	// Start before migrations so slow startup can be profiled.
	debug, err := startDebugListener(ctx, config.Debug)
	if err != nil {
		return err
	}
	defer debug.close(ctx)
	// Acquire ownership before migrations or any daemon/runner resources.
	binaries.EnsureDepsInstalled(ctx)
	if config.EmbeddedRunner {
		installKodeletSkill(ctx)
	}
	if err := db.RunMigrations(ctx, migrations.All()); err != nil {
		return errors.Wrap(err, "failed to run database migrations")
	}
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	serverConfig.InstanceID = convtypes.GenerateID()
	if config.Managed {
		serverConfig.LocalShutdown = cancel
	}

	logger.G(ctx).WithFields(map[string]any{
		"host":             serverConfig.Host,
		"port":             serverConfig.Port,
		"web_auth_mode":    serverConfig.WebAuthMode,
		"runner_auth_mode": serverConfig.RunnerAuthMode,
	}).Info("Starting Kodelet server")

	frontend, err := webui.NewHandler()
	if err != nil {
		return errors.Wrap(err, "failed to load the Web UI")
	}
	server, err := controlplane.NewServer(ctx, serverConfig, frontend)
	if err != nil {
		return errors.Wrap(err, "failed to initialize the server")
	}
	defer func() {
		if closeErr := server.Close(); closeErr != nil {
			logger.G(ctx).WithError(closeErr).Error("failed to shut down the server")
		}
	}()

	baseURL := serveBaseURL(serverConfig.Host, listener.Addr().(*net.TCPAddr).Port)
	browserURL := baseURL
	if serverConfig.WebAuthMode == controlplane.WebAuthModeOIDC {
		// OIDC state and session cookies belong to the callback origin, not
		// necessarily the listener address or the loopback discovery endpoint.
		redirect, _ := url.Parse(serverConfig.OIDC.RedirectURL)
		browserURL = redirect.Scheme + "://" + redirect.Host
	}
	// Foreground servers reachable on loopback are discoverable too, even
	// with authentication disabled, but local lifecycle commands may not
	// stop/restart them.
	localHost := localServerHost(serverConfig.Host)
	discoverable := localHost != ""
	if discoverable {
		token, webURL := serverConfig.AuthToken, ""
		switch serverConfig.WebAuthMode {
		case controlplane.WebAuthModeOIDC:
			token = serverConfig.LocalAuthToken
			webURL = browserURL
		case controlplane.WebAuthModeNone:
			token = ""
		}
		endpoint := serveBaseURL(localServerEndpointHost(localHost, listener.Addr()), listener.Addr().(*net.TCPAddr).Port)
		if err := publishLocalServer(directory, endpoint, token, serverConfig.InstanceID, config.Managed, webURL); err != nil {
			return errors.Wrap(err, "failed to publish local server connection")
		}
		defer os.Remove(filepath.Join(directory, "connection.json"))
		defer os.Remove(filepath.Join(directory, "client-token"))
	}
	webTokenConfigured := strings.TrimSpace(config.AuthToken) != ""
	runnerTokenConfigured := strings.TrimSpace(config.RunnerAuthToken) != ""
	if config.Managed {
		// Credentials are discovered through private state, never startup logs.
		webTokenConfigured, runnerTokenConfigured = true, true
	}
	presenter.Success(fmt.Sprintf("Kodelet server starting on %s", baseURL))
	switch serverConfig.WebAuthMode {
	case controlplane.WebAuthModeToken:
		presenter.Info("Web UI authentication mode: token")
		switch {
		case webTokenConfigured:
			presenter.Info("Authentication token: configured (value not displayed)")
		case discoverable:
			presenter.Info(fmt.Sprintf("Authentication token: generated (stored in %s)", filepath.Join(directory, "client-token")))
			presenter.Info("Open the Web UI with: kodelet server url --open")
		default:
			// Non-loopback binds publish no local state to discover.
			presenter.Info(fmt.Sprintf("Authentication token: %s", serverConfig.AuthToken))
			presenter.Info(fmt.Sprintf("Open this URL: %s", serveURLWithToken(baseURL, serverConfig.AuthToken)))
		}
	case controlplane.WebAuthModeOIDC:
		presenter.Info("Web UI authentication mode: OIDC")
		presenter.Info(fmt.Sprintf("Open this URL: %s", browserURL))
		if serverConfig.AuthToken != "" {
			presenter.Info("OIDC admin compatibility token: configured (value not displayed)")
		}
	case controlplane.WebAuthModeNone:
		if config.SkipAuth {
			presenter.Warning("Web UI authentication disabled (--skip-auth)")
		} else {
			presenter.Warning("Web UI authentication disabled (--web-auth-mode=none)")
		}
	}
	switch serverConfig.RunnerAuthMode {
	case controlplane.RunnerAuthModeToken:
		presenter.Info("Runner authentication mode: token")
		if runnerTokenConfigured {
			presenter.Info("Runner authentication token: configured (value not displayed)")
		} else {
			presenter.Info(fmt.Sprintf("Runner authentication token: %s", serverConfig.RunnerAuthToken))
		}
	case controlplane.RunnerAuthModeEnrollment:
		presenter.Info("Runner authentication mode: enrollment")
		presenter.Info(fmt.Sprintf("Approve runner enrollments at: %s/runner/enroll", browserURL))
	case controlplane.RunnerAuthModeNone:
		if config.SkipAuth {
			presenter.Warning("Runner authentication disabled (--skip-auth)")
		} else {
			presenter.Warning("Runner authentication disabled (--runner-auth-mode=none)")
		}
	}
	debug.report()
	if config.Managed {
		presenter.Info("Use 'kodelet server stop' to stop the background server")
	} else {
		presenter.Info("Press Ctrl+C to stop the server")
	}

	if err := server.Serve(ctx, listener); err != nil {
		return errors.Wrap(err, "Kodelet server failed")
	}

	presenter.Info("Kodelet server stopped")
	return nil
}

// listenServe explains how to choose another port when the configured one,
// usually the conventional default, is taken.
func listenServe(host string, port int, managed bool) (net.Listener, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err == nil {
		return listener, nil
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		remedy := "set serve.port in the configuration or pass --port"
		if managed {
			remedy = "set serve.port in the configuration and retry"
		}
		return nil, errors.Errorf("port %d on %s is already in use; %s (0 picks an available port)", port, host, remedy)
	}
	return nil, errors.Wrap(err, "could not listen on the configured server address; check --host and --port")
}

// localServerEndpointHost advertises the loopback address the listener
// actually bound. Resolving "localhost" can prefer [::1], where another local
// user could listen on the same well-known port and receive client credentials.
func localServerEndpointHost(host string, address net.Addr) string {
	if tcp, ok := address.(*net.TCPAddr); ok && tcp.IP.IsLoopback() {
		return tcp.IP.String()
	}
	return host
}

func serveBaseURL(host string, port int) string {
	displayHost := host
	if displayHost == "" {
		displayHost = "localhost"
	}
	if displayHost == "0.0.0.0" || displayHost == "::" {
		displayHost = "localhost"
	}
	if strings.Contains(displayHost, ":") && !strings.HasPrefix(displayHost, "[") {
		displayHost = "[" + displayHost + "]"
	}

	return fmt.Sprintf("http://%s:%d", displayHost, port)
}

func serveURLWithToken(baseURL string, authToken string) string {
	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		return baseURL
	}

	query := parsedURL.Query()
	query.Set("token", authToken)
	parsedURL.RawQuery = query.Encode()
	return parsedURL.String()
}
