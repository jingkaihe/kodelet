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
		Use:   "install --trust [--trust-service] <dir>",
		Short: "Install, update or re-enable a trusted Web UI plugin for all users",
		Long: `Upload plugin.json (for example, {"name":"budget","apiVersion":1}) and a prebuilt index.js (up to 4 MiB) from a local directory. Requires admin access. The server never builds or runs index.js.

Review the bundle before passing --trust. It runs unsandboxed on every user's page and can read data and act with that user's signed-in privileges, including an admin's. Installing the same name replaces and enables it.

If plugin.json declares a service, review it separately and also pass --trust-service. A stdio command runs unsandboxed as the daemon user. An exact server.mjs argument uploads that self-contained script (up to 4 MiB). HTTP service endpoints and tokens are configured only on the daemon.
Service installs require an admin bearer token, authenticated web mode and serve.web_plugin_services.enabled: true on the daemon.`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginCommand,
	}
	install.Flags().Bool("trust", false, "Trust this JavaScript to run with every signed-in user's privileges (required)")
	install.Flags().Bool("trust-service", false, "Approve the reviewed service to run as the daemon user or receive HTTP calls (requires --trust)")
	list := &cobra.Command{
		Use:   "list",
		Short: "List installed Web UI plugins, including disabled ones",
		Args:  cobra.NoArgs,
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
		Long: `Remove a plugin and its service for all users, whether it is enabled or not. Requires admin access. Open pages keep running it until they reload.

Data that a local service saved stays on the server, and a later install with the same name uses it again. Pass --purge to delete it for good, for every user, including data that an earlier uninstall kept. An external HTTP service manages its own data.`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginCommand,
	}
	uninstall.Flags().Bool("purge", false, "Also permanently delete the data that the plugin's local service saved")
	cmd.AddCommand(install, list, disable, uninstall)
	return cmd
}

func runWebPluginCommand(cmd *cobra.Command, args []string) error {
	var request webplugins.InstallRequest
	var err error
	if cmd.Name() == "install" {
		trust, _ := cmd.Flags().GetBool("trust")
		trustService, _ := cmd.Flags().GetBool("trust-service")
		request, err = webplugins.ReadDirectoryWithService(args[0], trust, trustService)
		if err != nil {
			return err
		}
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
		_, err = fmt.Fprintf(out, "Installed and enabled %s (%s). Reload the Web UI to use it.\n", p.Name, p.Digest)
		return err
	case "disable":
		if err := client.DisableWebPlugin(ctx, args[0]); err != nil {
			return errors.Wrap(err, "could not disable web plugin")
		}
		_, err = fmt.Fprintf(out, "Disabled %s. Reload any open pages to stop running it.\n", args[0])
		return err
	case "uninstall":
		purge, _ := cmd.Flags().GetBool("purge")
		removal, err := client.UninstallWebPlugin(ctx, args[0], purge)
		if err != nil {
			return errors.Wrap(err, "could not uninstall web plugin")
		}
		_, err = fmt.Fprintln(out, describeRemoval(removal))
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

func describeRemoval(r webplugins.Removal) string {
	const reload = "Reload any open pages to stop running it."
	switch {
	case !r.Uninstalled:
		return fmt.Sprintf("Deleted the service data kept from an earlier install of %s.", r.Name)
	case r.Data == "deleted":
		return fmt.Sprintf("Uninstalled %s and deleted its service data. %s", r.Name, reload)
	case r.Data == "kept":
		return fmt.Sprintf("Uninstalled %s. %s\nIts service data was kept. To delete it for good, run this again with --purge.", r.Name, reload)
	}
	return fmt.Sprintf("Uninstalled %s. %s", r.Name, reload)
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
