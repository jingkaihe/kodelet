package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/jingkaihe/kodelet/pkg/version"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func init() {
	rootCmd.AddCommand(newWebPluginCommand())
}

func newWebPluginCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "web-plugin",
		Short: "Build, try and manage Web UI plugins",
		Long:  "Manage Web UI plugins for all users of the selected server. Requires admin access. Plugins run in each user's browser with that user's signed-in privileges.\n\nTo build one, run 'kodelet web-plugin source' for the guide and the code it builds on, and try it with 'kodelet web-plugin check' before installing it.",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	addRemoteAdministrationFlags(cmd)
	install := &cobra.Command{
		Use:   "install <dir | owner/repo[@ref]>",
		Short: "Install or update trusted Web UI plugins for all users",
		Long: `Upload plugin.json (for example, {"name":"budget","apiVersion":1}) and index.js (up to 4 MiB) from a local directory, or every plugin in a GitHub repository's web-plugins/<name>/ directories. Requires admin access. The server never builds or runs index.js.

If plugin.json has "build":{"index":"main.jsx"}, this first bundles that source file on this machine, using Bun or Node.js. Add "server" to build a service's server.mjs.

This shows what would be installed and asks first. If there is no terminal to ask on, review that and pass --trust. The bundle runs unsandboxed on every user's page and can read data and act with that user's signed-in privileges, including an admin's. Installing the same name replaces it, and a disabled plugin stays disabled. Replacing one that came from somewhere else needs --force.

Approval also covers any service in plugin.json. A stdio command runs unsandboxed as the daemon user. An exact server.mjs argument uploads that self-contained script (up to 4 MiB). HTTP service endpoints and tokens are configured only on the daemon.
Service installs require an admin bearer token, authenticated web mode and serve.web_plugin_services.enabled: true on the daemon.`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginCommand,
	}
	install.Flags().Bool("trust", false, "Install without asking: the plugin runs with every signed-in user's privileges, and its service on the server")
	install.Flags().Bool("force", false, "Replace a plugin of the same name that came from somewhere else")
	install.Flags().Bool("trust-service", false, "")
	_ = install.Flags().MarkDeprecated("trust-service", "--trust covers services too")
	list := &cobra.Command{
		Use:   "list",
		Short: "List installed Web UI plugins, including disabled ones",
		Args:  cobra.NoArgs,
		RunE:  runWebPluginCommand,
	}
	enable := &cobra.Command{
		Use:   "enable <name>",
		Short: "Enable an installed Web UI plugin and its service",
		Args:  cobra.ExactArgs(1),
		RunE:  runWebPluginCommand,
	}
	disable := &cobra.Command{
		Use:   "disable <name>",
		Short: "Disable a Web UI plugin and its service (already open pages must reload)",
		Args:  cobra.ExactArgs(1),
		RunE:  runWebPluginCommand,
	}
	uninstall := &cobra.Command{
		Use:   "uninstall [--purge] <name>",
		Short: "Uninstall a Web UI plugin and its service, keeping the service's data unless --purge",
		Long: `Remove a plugin and its service for all users. Already open pages must reload.

A local service's data stays on the server for a later install of the same name. Use --purge to delete it permanently for every user, even after an earlier uninstall. External HTTP services keep their own data.`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginCommand,
	}
	uninstall.Flags().Bool("purge", false, "Also permanently delete the data its local service saved")
	cmd.AddCommand(
		webPluginTool("source", "Write out the guide and source code for building Web UI plugins"),
		webPluginTool("check <dir>", "Try a Web UI plugin on a temporary server, with screenshots"),
		install, list, enable, disable, uninstall,
	)
	return cmd
}

func webPluginTool(use, short string) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, DisableFlagParsing: true, RunE: execWebPluginTool}
	cmd.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		if err := execWebPluginTool(cmd, []string{"--help"}); err != nil {
			cmd.PrintErrln(err)
		}
	})
	return cmd
}

// Use the matching executable beside kodelet, never another installation on PATH.
func execWebPluginTool(cmd *cobra.Command, args []string) error {
	host, err := os.Executable()
	if err != nil {
		return err
	}
	host, err = filepath.EvalSymlinks(host)
	if err != nil {
		return err
	}
	const name = "kodelet-command-web-plugin"
	tool := exec.Command(filepath.Join(filepath.Dir(host), name), append([]string{cmd.Name()}, args...)...)
	tool.Env = append(os.Environ(),
		"KODELET_EXECUTABLE="+host,
		"KODELET_CLI_VERSION="+version.Version,
		"KODELET_BROWSER_EXECUTABLE="+viper.GetString("browser.executable"),
	)
	return errors.Wrapf(syscall.Exec(tool.Path, tool.Args, tool.Environ()), "install %s next to %s from the same release", name, host)
}

func runWebPluginCommand(cmd *cobra.Command, args []string) error {
	if cmd.Name() == "install" {
		return installWebPlugins(cmd, args[0])
	}
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), webPluginRequestTimeout)
	defer cancel()
	switch cmd.Name() {
	case "enable", "disable":
		enable := cmd.Name() == "enable"
		if err := client.SetWebPluginEnabled(ctx, args[0], enable); err != nil {
			return errors.Wrapf(err, "could not %s web plugin", cmd.Name())
		}
		if enable {
			printWebPluginDone(cmd, "Enabled", args[0], reloadToUse)
		} else {
			printWebPluginDone(cmd, "Disabled", args[0], reloadToStop)
		}
		return nil
	case "uninstall":
		purge, _ := cmd.Flags().GetBool("purge")
		if err := client.UninstallWebPlugin(ctx, args[0], purge); err != nil {
			return errors.Wrap(err, "could not uninstall web plugin")
		}
		data := keptData + args[0]
		if purge {
			data = "Any data its service saved was deleted."
		}
		printWebPluginDone(cmd, "Uninstalled", args[0], reloadToStop, data)
		return nil
	case "list":
		plugins, err := client.ListWebPlugins(ctx)
		if err != nil {
			return errors.Wrap(err, "could not list web plugins")
		}
		return printWebPlugins(cmd.OutOrStdout(), plugins)
	}
	return errors.Errorf("unknown web plugin command %q", cmd.Name())
}

const (
	reloadToUse  = "Reload the Web UI to use it."
	reloadToStop = "Reload any open pages to stop running it."
	keptData     = "Any data its service saved was kept. To delete it: kodelet web-plugin uninstall --purge "
)

// printWebPluginDone reports a change to a web plugin, and the server it was made on.
func printWebPluginDone(cmd *cobra.Command, done, name string, details ...string) {
	server, _ := serverFlagOrConfig(cmd)
	printDone(cmd, fmt.Sprintf("%s %s on %s", done, name, server), details...)
}

func printInstalledWebPlugin(cmd *cobra.Command, p webplugins.Installation) {
	done, details := "Installed", []string{reloadToUse}
	if !p.Enabled {
		done, details = "Updated", []string{"It's still disabled. To use it: kodelet web-plugin enable " + p.Name}
	}
	if service := p.ServiceSummary(); service != "" {
		details = append(details, "Its service "+service)
	}
	printWebPluginDone(cmd, done, p.Name, details...)
}

func printWebPlugins(out io.Writer, plugins []webplugins.Installation) error {
	if len(plugins) == 0 {
		_, err := fmt.Fprintln(out, "No web plugins installed.")
		return err
	}
	output := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(output, "Name\tAPI version\tStatus\tService\tSource\tSHA-256")
	for _, p := range plugins {
		status := "disabled"
		if p.Enabled {
			status = "enabled"
		}
		service := "-"
		if p.Service != nil {
			service = p.Service.Transport
		}
		fmt.Fprintf(output, "%s\t%d\t%s\t%s\t%s\t%s\n", p.Name, p.APIVersion, status, service, p.Source, p.Digest)
	}
	if err := output.Flush(); err != nil {
		return err
	}
	for _, p := range plugins {
		for _, report := range p.Errors {
			// Any signed-in user can report one, so it can't be trusted in a terminal.
			message, _, _ := strings.Cut(report.Message, "\n")
			fmt.Fprintf(out, "\n%s failed on a page %d time(s), last at %s: %+q\n",
				p.Name, report.Count, report.LastSeen.Local().Format(time.DateTime), message)
		}
	}
	return nil
}
