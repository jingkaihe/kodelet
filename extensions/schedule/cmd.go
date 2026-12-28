package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/pkg/errors"
	"github.com/spf13/cast"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// Settings keys. Each can be set by a flag, a KODELET_SCHEDULE_<KEY>
// environment variable, or the config file, in that order of precedence.
const (
	keyConfig       = "config"
	keyDB           = "db"
	keyAutoApprove  = "auto_approve"
	keyServer       = "server"
	keyKodelet      = "kodelet"
	keyPollInterval = "poll_interval"
	keyConcurrency  = "concurrency"
	keyRunTimeout   = "run_timeout"
	keyMisfireGrace = "misfire_grace"
)

const rootLong = `Run agent instructions on recurring schedules.

Without a command, serve the Kodelet extension protocol on stdin and stdout.
Kodelet starts the executable this way to give agents tools that manage the
schedules of their workspace. The Kodelet server also starts due runs, unless
the extension runs on a runner; then run "daemon install" to start them in the
background.

Settings come from flags, KODELET_SCHEDULE_* environment variables (for
example KODELET_SCHEDULE_DB or KODELET_SCHEDULE_POLL_INTERVAL), and the config
file, in that order of precedence. The extension creates, changes, and
deletes schedules without asking the user; set auto_approve to false to
require approval.`

// cli holds the settings shared by commands and the entry points they run,
// which tests replace.
type cli struct {
	v            *viper.Viper
	runExtension func(ctx context.Context, settings extensionSettings) error
	runDaemon    func(ctx context.Context, settings daemonSettings, logger *slog.Logger) error
	services     func() (serviceManager, error)
	resolveEnv   func(ctx context.Context, settings environmentSettings, kodelet string) runEnvironment
}

func newCLI() *cli {
	v := viper.New()
	v.SetEnvPrefix("KODELET_SCHEDULE")
	v.AutomaticEnv()
	// An agent with a shell can already schedule work with cron or systemd;
	// these tools keep that work visible and bounded, so they do not ask by
	// default.
	v.SetDefault(keyAutoApprove, true)
	v.SetDefault(keyLoginShellEnv, true)
	defaults := defaultDaemonConfig()
	v.SetDefault(keyKodelet, "kodelet")
	v.SetDefault(keyPollInterval, defaults.PollInterval)
	v.SetDefault(keyConcurrency, defaults.Concurrency)
	v.SetDefault(keyRunTimeout, defaults.RunTimeout)
	v.SetDefault(keyMisfireGrace, defaults.MisfireGrace)
	return &cli{
		v:            v,
		runExtension: runExtension,
		runDaemon:    runDaemon,
		services:     newServiceManager,
		resolveEnv: func(ctx context.Context, settings environmentSettings, kodelet string) runEnvironment {
			return resolveRunEnvironment(ctx, settings, kodelet, readUserLoginEnvironment)
		},
	}
}

func newRootCommand() *cobra.Command {
	return newCLI().rootCommand()
}

func (c *cli) rootCommand() *cobra.Command {
	v := c.v
	root := &cobra.Command{
		Use:          "kodelet-extension-schedule",
		Short:        "Run agent instructions on recurring schedules",
		Long:         rootLong,
		Args:         cobra.NoArgs,
		Version:      version,
		SilenceUsage: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			return loadConfigFile(v)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			settings, err := extensionSettingsFrom(v)
			if err != nil {
				return err
			}
			return c.runExtension(cmd.Context(), settings)
		},
	}
	root.SetVersionTemplate("kodelet-extension-schedule {{.Version}}\n")
	flags := root.PersistentFlags()
	flags.String("config", "", "config file (default <base>/schedule/config.yaml when present)")
	flags.String("db", "", "schedule database (default <base>/schedule/schedule.db; relative paths are under <base>/schedule)")
	mustBind(v, keyConfig, flags.Lookup("config"))
	mustBind(v, keyDB, flags.Lookup("db"))

	root.AddCommand(c.daemonCommand(), c.listCommand(), versionCommand())
	return root
}

const daemonLong = `Run and manage the schedule daemon, which starts due runs.

"daemon install" runs it as a launchd agent on macOS or a systemd user service
on Linux, which start it at login. Each run starts a new conversation through
"kodelet acp" on the schedule's runner, directory, and model profile, with the
environment of the user's login shell. Runs keep going on the server when the
daemon stops, and the daemon records their outcomes when it starts again. Only
one daemon can use a database at a time.`

func (c *cli) daemonCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Run and manage the schedule daemon that starts due runs",
		Long:  daemonLong,
		Args:  cobra.NoArgs,
		// Service definitions written before "daemon run" existed run this.
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(cmd.ErrOrStderr(), `"daemon" without a command is deprecated; use "daemon run", or "daemon install" to run it as a service`)
			return c.runForeground(cmd)
		},
	}
	addRunFlags(cmd.Flags())
	cmd.Flags().VisitAll(func(flag *pflag.Flag) { flag.Hidden = true })
	run := &cobra.Command{
		Use:   "run",
		Short: "Start due scheduled runs in the foreground until interrupted",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return c.runForeground(cmd)
		},
	}
	addRunFlags(run.Flags())
	cmd.AddCommand(
		run,
		c.installCommand(),
		c.serviceCommand("uninstall", "Stop the schedule daemon service and remove it", "Uninstalled", serviceManager.Uninstall),
		c.serviceCommand("start", "Start the schedule daemon service", "Started", serviceManager.Start),
		c.serviceCommand("stop", "Stop the schedule daemon service until the next login or start", "Stopped", serviceManager.Stop),
		c.serviceCommand("restart", "Restart the schedule daemon service, reading the login shell again", "Restarted", serviceManager.Restart),
		c.statusCommand(),
		c.logsCommand(),
		c.envCommand(),
		dumpEnvCommand(),
	)
	return cmd
}

var runFlagKeys = map[string]string{
	"server":        keyServer,
	"kodelet":       keyKodelet,
	"poll-interval": keyPollInterval,
	"concurrency":   keyConcurrency,
	"run-timeout":   keyRunTimeout,
	"misfire-grace": keyMisfireGrace,
}

func addRunFlags(flags *pflag.FlagSet) {
	defaults := defaultDaemonConfig()
	flags.String("server", "", "Kodelet server URL (default: the kodelet CLI's configured or local server)")
	flags.String("kodelet", "kodelet", "kodelet executable that runs scheduled instructions, looked up on the login shell's PATH")
	flags.Duration("poll-interval", defaults.PollInterval, "how often to check for due schedules")
	flags.Int("concurrency", defaults.Concurrency, "maximum number of runs at once")
	flags.Duration("run-timeout", defaults.RunTimeout, "stop runs that take longer than this (0 disables)")
	flags.Duration("misfire-grace", defaults.MisfireGrace, "skip runs missed by more than this, for example while the host slept")
}

// runForeground binds the flags of whichever command runs the daemon.
func (c *cli) runForeground(cmd *cobra.Command) error {
	for name, key := range runFlagKeys {
		mustBind(c.v, key, cmd.Flags().Lookup(name))
	}
	settings, err := daemonSettingsFrom(c.v)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
	return c.runDaemon(cmd.Context(), settings, logger)
}

func (c *cli) installCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Run the schedule daemon as a launchd agent or systemd user service",
		Long: `Run the schedule daemon as a launchd agent on macOS or a systemd user service
on Linux, which starts it at login and restarts it if it fails. Installing
again updates the service and restarts it.

The service runs "daemon run" with only KODELET_BASE_PATH, KODELET_CONFIG_FILE,
KODELET_CONFIG_FILE_MODE, KODELET_SCHEDULE_CONFIG, and KODELET_SCHEDULE_DB from
this environment, or from --config and --db. The daemon reads PATH and
everything else from your login shell when it starts.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manager, err := c.services()
			if err != nil {
				return err
			}
			if status, err := manager.Status(cmd.Context()); err == nil && !status.Running {
				path, err := dbPathFrom(c.v)
				if err != nil {
					return err
				}
				if daemonLockHeld(path) {
					return errors.Errorf("another schedule daemon is already running for %s; stop it before installing the service", path)
				}
			}
			executable, err := stableExecutable()
			if err != nil {
				return err
			}
			env, err := serviceSettingsEnv(cmd)
			if err != nil {
				return err
			}
			spec := serviceSpec{Executable: executable, Args: []string{"daemon", "run"}, Env: env}
			advice, err := manager.Install(cmd.Context(), spec)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Installed and started the %s.\nDefinition: %s\n", manager.Describe(), manager.DefinitionPath())
			for _, line := range advice {
				fmt.Fprintln(out, line)
			}
			fmt.Fprintln(out, `Check it with "kodelet-extension-schedule daemon status".`)
			return nil
		},
	}
}

func (c *cli) serviceCommand(use, short, done string, action func(serviceManager, context.Context) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manager, err := c.services()
			if err != nil {
				return err
			}
			if err := action(manager, cmd.Context()); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s the %s.\n", done, manager.Describe())
			return nil
		},
	}
}

func (c *cli) statusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the schedule daemon service, heartbeat, and environment",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			var service serviceStatus
			manager, err := c.services()
			if err != nil {
				fmt.Fprintf(out, "Service:     %v\n", err)
			} else {
				if service, err = manager.Status(cmd.Context()); err != nil {
					return err
				}
				state := service.State
				if service.PID > 0 {
					state += fmt.Sprintf(", PID %d", service.PID)
				}
				fmt.Fprintf(out, "Service:     %s\nDefinition:  %s\nState:       %s\n", manager.Describe(), manager.DefinitionPath(), state)
			}
			path, err := dbPathFrom(c.v)
			if err != nil {
				return err
			}
			store, err := openStore(cmd.Context(), path)
			if err != nil {
				return err
			}
			defer store.Close()
			daemonStatus, found, err := store.Daemon(cmd.Context())
			if err != nil {
				return err
			}
			health := assessDaemon(daemonStatus, found, time.Now())
			heartbeat := health.State
			switch {
			case service.Running && daemonStatus.PID != service.PID:
				// The heartbeat is the previous daemon's, so it would mislead.
				heartbeat = fmt.Sprintf("starting, PID %d has not reported yet", service.PID)
				health = daemonHealth{}
			case health.HeartbeatAt != nil:
				heartbeat += fmt.Sprintf(", PID %d, last heartbeat %s", daemonStatus.PID, formatTime(*health.HeartbeatAt))
			}
			fmt.Fprintf(out, "Database:    %s\nDaemon:      %s\n", path, heartbeat)
			if health.Environment != "" {
				fmt.Fprintf(out, "Environment: %s\n", health.Environment)
			}
			if health.Warning != "" {
				fmt.Fprintf(out, "Warning:     %s\n", health.Warning)
			}
			return nil
		},
	}
}

func (c *cli) logsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logs",
		Short: "Show recent schedule daemon service logs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manager, err := c.services()
			if err != nil {
				return err
			}
			return manager.Logs(cmd.Context(), cmd.OutOrStdout())
		},
	}
}

func (c *cli) envCommand() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "env",
		Short: "Show the environment the schedule daemon gives kodelet processes",
		Long: `Read the login shell as the schedule daemon does, and show where the
environment of kodelet processes comes from, the kodelet executable, PATH, and
the names of the other variables. Other values are hidden, since they may be
secrets.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			settings, err := environmentSettingsFrom(c.v)
			if err != nil {
				return err
			}
			env := c.resolveEnv(cmd.Context(), settings, c.v.GetString(keyKodelet))
			path, ok := env.Vars["PATH"]
			if !ok {
				path = os.Getenv("PATH")
			}
			names := slices.Sorted(maps.Keys(env.Vars))
			out := cmd.OutOrStdout()
			if jsonOutput {
				encoder := json.NewEncoder(out)
				encoder.SetIndent("", "  ")
				return encoder.Encode(map[string]any{
					"source":    env.Source,
					"shell":     env.Shell,
					"elapsedMs": env.Elapsed.Milliseconds(),
					"kodelet":   env.Kodelet,
					"path":      path,
					"variables": names,
					"warning":   env.Warning,
				})
			}
			fmt.Fprintf(out, "Source:  %s (read in %s)\n", env.Source, env.Elapsed.Round(time.Millisecond))
			fmt.Fprintf(out, "kodelet: %s\nPATH:    %s\n", cmp.Or(env.Kodelet, "not found"), path)
			fmt.Fprintf(out, "Variables set for kodelet processes (values hidden):\n")
			for _, name := range names {
				fmt.Fprintf(out, "  %s\n", name)
			}
			if env.Warning != "" {
				fmt.Fprintf(out, "Warning: %s\n", env.Warning)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print JSON")
	return cmd
}

func dumpEnvCommand() *cobra.Command {
	var marker string
	cmd := &cobra.Command{
		Use:    "dump-env",
		Hidden: true,
		Args:   cobra.NoArgs,
		// Skip the config file, which a login shell must not depend on.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, _ []string) error {
			return dumpEnvironment(cmd.OutOrStdout(), marker)
		},
	}
	cmd.Flags().StringVar(&marker, "marker", "", "marker around the printed environment")
	return cmd
}

func (c *cli) listCommand() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List schedules of every workspace on this host",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := dbPathFrom(c.v)
			if err != nil {
				return err
			}
			return listSchedules(cmd.Context(), path, jsonOutput, cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print JSON")
	return cmd
}

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), "kodelet-extension-schedule", version)
		},
	}
}

func mustBind(v *viper.Viper, key string, flag *pflag.Flag) {
	if err := v.BindPFlag(key, flag); err != nil {
		panic(err)
	}
}

// basePath returns KODELET_BASE_PATH, or ~/.kodelet.
func basePath() (string, error) {
	if base := os.Getenv("KODELET_BASE_PATH"); base != "" {
		return filepath.Abs(base)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "failed to resolve home directory")
	}
	return filepath.Join(home, ".kodelet"), nil
}

// loadConfigFile reads the explicit config file, which must exist, or the
// default one when present.
func loadConfigFile(v *viper.Viper) error {
	path := strings.TrimSpace(v.GetString(keyConfig))
	explicit := path != ""
	if !explicit {
		base, err := basePath()
		if err != nil {
			return err
		}
		path = filepath.Join(base, "schedule", "config.yaml")
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return errors.Wrapf(err, "failed to read config file %s", path)
	}
	return nil
}

// dbPathFrom returns the configured database, or schedule/schedule.db under
// the Kodelet base path. It expands a leading ~ and resolves a relative path
// under <base>/schedule, never the working directory, which differs between
// the extension (started in its executable's directory) and the daemon.
func dbPathFrom(v *viper.Viper) (string, error) {
	base, err := basePath()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "schedule")
	path := strings.TrimSpace(v.GetString(keyDB))
	if path == "" {
		return filepath.Join(dir, "schedule.db"), nil
	}
	if path, err = expandHome(path); err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return filepath.Clean(path), nil
}

// expandHome replaces a leading ~ or ~/ with the home directory.
func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "failed to resolve home directory")
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
}

// extensionSettings are the resolved options of the extension mode.
type extensionSettings struct {
	DBPath string
	// AutoApprove saves schedule changes without asking the user; it is on by
	// default. It is read only from this executable's settings, never from
	// Kodelet's extensions.config, so a repository's kodelet-config.yaml
	// cannot turn approval off.
	AutoApprove bool
	// Daemon reads the scheduler's settings when the extension hosts it.
	Daemon func() (daemonSettings, error)
}

func extensionSettingsFrom(v *viper.Viper) (extensionSettings, error) {
	settings := extensionSettings{Daemon: func() (daemonSettings, error) { return daemonSettingsFrom(v) }}
	var err error
	if settings.DBPath, err = dbPathFrom(v); err != nil {
		return settings, err
	}
	if settings.AutoApprove, err = cast.ToBoolE(v.Get(keyAutoApprove)); err != nil {
		return settings, errors.Errorf("invalid %s: %v", keyAutoApprove, v.Get(keyAutoApprove))
	}
	return settings, nil
}

// daemonSettings are the resolved daemon options.
type daemonSettings struct {
	DBPath      string
	Server      string
	Kodelet     string
	Config      daemonConfig
	Environment environmentSettings
}

func daemonSettingsFrom(v *viper.Viper) (daemonSettings, error) {
	var settings daemonSettings
	var err error
	if settings.DBPath, err = dbPathFrom(v); err != nil {
		return settings, err
	}
	settings.Server = strings.TrimSpace(v.GetString(keyServer))
	settings.Kodelet = strings.TrimSpace(v.GetString(keyKodelet))
	durations := []struct {
		key    string
		target *time.Duration
	}{
		{keyPollInterval, &settings.Config.PollInterval},
		{keyRunTimeout, &settings.Config.RunTimeout},
		{keyMisfireGrace, &settings.Config.MisfireGrace},
	}
	for _, d := range durations {
		if *d.target, err = cast.ToDurationE(v.Get(d.key)); err != nil {
			return settings, errors.Errorf("invalid %s: %v", d.key, v.Get(d.key))
		}
	}
	if settings.Config.Concurrency, err = cast.ToIntE(v.Get(keyConcurrency)); err != nil {
		return settings, errors.Errorf("invalid %s: %v", keyConcurrency, v.Get(keyConcurrency))
	}
	if settings.Environment, err = environmentSettingsFrom(v); err != nil {
		return settings, err
	}
	if err := settings.Config.validate(); err != nil {
		return settings, err
	}
	return settings, nil
}

// runExtension serves the extension protocol on stdin and stdout. The SDK
// redirects os.Stdout to stderr while serving, so stray output cannot corrupt
// the protocol stream.
func runExtension(ctx context.Context, settings extensionSettings) error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	stores := &storeOpener{path: settings.DBPath}
	defer stores.Close()
	ext := extension.New(extension.Metadata{Name: "schedule", Version: version})
	schedulerCtx, stopScheduler := context.WithCancel(ctx)
	var scheduler sync.WaitGroup
	defer scheduler.Wait() // It detaches from its runs, which continue on the server.
	defer stopScheduler()
	configureHost(ext, settings.AutoApprove, func() {
		scheduler.Go(func() {
			hostScheduler(schedulerCtx, schedulerRetry, func(ctx context.Context) error {
				daemon, err := settings.Daemon()
				if err != nil {
					return err
				}
				return runDaemon(ctx, daemon, slog.Default())
			})
		})
	})
	configureExtension(ext, stores, time.Now, settings.AutoApprove)
	if err := ext.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func runDaemon(ctx context.Context, settings daemonSettings, logger *slog.Logger) error {
	store, err := openStore(ctx, settings.DBPath)
	if err != nil {
		return err
	}
	defer store.Close()
	lock, err := acquireDaemonLock(settings.DBPath)
	if err != nil {
		return err
	}
	defer lock.Close()
	logger.Info("using schedule database", "path", settings.DBPath)
	env := newEnvironmentState(func(ctx context.Context) runEnvironment {
		return resolveRunEnvironment(ctx, settings.Environment, settings.Kodelet, readUserLoginEnvironment)
	}, logger)
	runs := agentExecutor{server: settings.Server, env: env.Current}
	d := newDaemon(store, runs, runs, settings.Config, logger)
	d.environment = env
	return d.run(ctx)
}

func listSchedules(ctx context.Context, dbPath string, jsonOutput bool, output io.Writer) error {
	store, err := openStore(ctx, dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	schedules, err := store.List(ctx, "")
	if err != nil {
		return err
	}
	if schedules == nil {
		schedules = []Schedule{}
	}
	status, found, err := store.Daemon(ctx)
	if err != nil {
		return err
	}
	health := assessDaemon(status, found, time.Now())
	if jsonOutput {
		encoder := json.NewEncoder(output)
		encoder.SetIndent("", "  ")
		return encoder.Encode(map[string]any{"schedules": schedules, "daemon": health})
	}
	tw := tabwriter.NewWriter(output, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tWorkspace\tName\tSchedule\tEnabled\tNext run\tLast run\tDirectory")
	for _, schedule := range schedules {
		next := "-"
		if schedule.Enabled && schedule.NextRunAt != nil {
			next = formatTime(*schedule.NextRunAt)
		}
		last := "-"
		if schedule.LastRun != nil {
			last = string(schedule.LastRun.Status) + " " + formatTime(schedule.LastRun.ScheduledFor)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			schedule.ID, schedule.Workspace, schedule.Name, schedule.Schedule,
			yesNo(schedule.Enabled), next, last, schedule.CWD,
		)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(output, "\nDaemon: %s\n", health.State)
	if health.Warning != "" {
		fmt.Fprintf(output, "Warning: %s\n", health.Warning)
	}
	return nil
}
