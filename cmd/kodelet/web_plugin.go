package main

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(newWebPluginCommand())
}

func newWebPluginCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "web-plugin",
		Short: "Manage trusted Web UI plugins on the server (admin only)",
		Long:  "Manage Web UI plugins for all users of the selected server. Requires admin access. Plugins run in each user's browser with that user's signed-in privileges.",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	addRemoteAdministrationFlags(cmd)
	install := &cobra.Command{
		Use:   "install --trust <dir>",
		Short: "Install or update a trusted Web UI plugin for all users",
		Long: `Upload plugin.json (for example, {"name":"budget","apiVersion":1}) and a prebuilt index.js (up to 4 MiB) from a local directory. Requires admin access. The server never builds or runs index.js.

Review the plugin before passing --trust; without it, this only shows what would be installed. The bundle runs unsandboxed on every user's page and can read data and act with that user's signed-in privileges, including an admin's. Installing the same name replaces it, and a disabled plugin stays disabled.

--trust also covers any service in plugin.json. A stdio command runs unsandboxed as the daemon user. An exact server.mjs argument uploads that self-contained script (up to 4 MiB). HTTP service endpoints and tokens are configured only on the daemon.
Service installs require an admin bearer token, authenticated web mode and serve.web_plugin_services.enabled: true on the daemon.`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginCommand,
	}
	install.Flags().Bool("trust", false, "Trust the plugin to run with every signed-in user's privileges, and its service on the server (required)")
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
	cmd.AddCommand(install, list, enable, disable, uninstall)
	return cmd
}

func runWebPluginCommand(cmd *cobra.Command, args []string) error {
	var request webplugins.InstallRequest
	var err error
	if cmd.Name() == "install" {
		request, err = webplugins.ReadDirectory(args[0])
		if err != nil {
			return err
		}
		if trust, _ := cmd.Flags().GetBool("trust"); !trust {
			printWebPluginReview(cmd.OutOrStdout(), request.Manifest)
			return errors.New("not installed: review the plugin, then pass --trust")
		}
		request.Approve()
	}
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()
	out := cmd.OutOrStdout()
	switch cmd.Name() {
	case "install":
		p, err := client.InstallWebPlugin(ctx, request)
		if err != nil {
			return errors.Wrap(err, "could not install web plugin")
		}
		printInstalledWebPlugin(out, p)
		return nil
	case "enable":
		if err := client.SetWebPluginEnabled(ctx, args[0], true); err != nil {
			return errors.Wrap(err, "could not enable web plugin")
		}
		_, err = fmt.Fprintf(out, "Enabled %s. Reload the Web UI to use it.\n", args[0])
		return err
	case "disable":
		if err := client.SetWebPluginEnabled(ctx, args[0], false); err != nil {
			return errors.Wrap(err, "could not disable web plugin")
		}
		_, err = fmt.Fprintf(out, "Disabled %s. Reload any open pages to stop running it.\n", args[0])
		return err
	case "uninstall":
		purge, _ := cmd.Flags().GetBool("purge")
		if err := client.UninstallWebPlugin(ctx, args[0], purge); err != nil {
			return errors.Wrap(err, "could not uninstall web plugin")
		}
		data := "Any data its service saved was kept; add --purge to delete it."
		if purge {
			data = "Any data its service saved was deleted."
		}
		_, err = fmt.Fprintf(out, "Uninstalled %s. %s Reload any open pages to stop running it.\n", args[0], data)
		return err
	case "list":
		plugins, err := client.ListWebPlugins(ctx)
		if err != nil {
			return errors.Wrap(err, "could not list web plugins")
		}
		return printWebPlugins(out, plugins)
	}
	return errors.Errorf("unknown web plugin command %q", cmd.Name())
}

// printWebPluginReview shows what installing a plugin would let it do.
func printWebPluginReview(out io.Writer, m webplugins.Manifest) {
	fmt.Fprintf(out, "%s\n  Browser: runs for everyone on the server, with each user's access\n", m.Name)
	if service := m.ServiceSummary(); service != "" {
		fmt.Fprintf(out, "  Service: %s\n", service)
	}
}

func printInstalledWebPlugin(out io.Writer, p webplugins.Installation) {
	if p.Enabled {
		fmt.Fprintf(out, "Installed and enabled %s (%s). Reload the Web UI to use it.\n", p.Name, p.Digest)
	} else {
		fmt.Fprintf(out, "Updated %s (%s). It's still disabled; to use it, run: kodelet web-plugin enable %s\n", p.Name, p.Digest, p.Name)
	}
	if service := p.ServiceSummary(); service != "" {
		fmt.Fprintf(out, "Its service %s\n", service)
	}
}

func printWebPlugins(out io.Writer, plugins []webplugins.Installation) error {
	if len(plugins) == 0 {
		_, err := fmt.Fprintln(out, "No web plugins installed.")
		return err
	}
	output := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(output, "Name\tAPI version\tStatus\tService\tSHA-256")
	for _, p := range plugins {
		status := "disabled"
		if p.Enabled {
			status = "enabled"
		}
		service := "-"
		if p.Service != nil {
			service = p.Service.Transport
		}
		fmt.Fprintf(output, "%s\t%d\t%s\t%s\t%s\n", p.Name, p.APIVersion, status, service, p.Digest)
	}
	return output.Flush()
}
