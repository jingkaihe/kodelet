package main

import (
	"context"
	"fmt"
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
Service installs require an admin bearer token, authenticated web mode and KODELET_ALLOW_WEB_PLUGIN_SERVICES=1 on the daemon.`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginInstall,
	}
	install.Flags().Bool("trust", false, "Trust this JavaScript to run with every signed-in user's privileges (required)")
	install.Flags().Bool("trust-service", false, "Approve the reviewed service to run as the daemon user or receive HTTP calls (requires --trust)")
	list := &cobra.Command{
		Use:   "list",
		Short: "List installed Web UI plugins, including disabled ones",
		Args:  cobra.NoArgs,
		RunE:  runWebPluginList,
	}
	disable := &cobra.Command{
		Use:   "disable <name>",
		Short: "Disable a Web UI plugin and its service (already open pages must reload)",
		Args:  cobra.ExactArgs(1),
		RunE:  runWebPluginDisable,
	}
	cmd.AddCommand(install, list, disable)
	return cmd
}

func runWebPluginInstall(cmd *cobra.Command, args []string) error {
	trust, _ := cmd.Flags().GetBool("trust")
	trustService, _ := cmd.Flags().GetBool("trust-service")
	request, err := webplugins.ReadDirectoryWithService(args[0], trust, trustService)
	if err != nil {
		return err
	}
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()
	p, err := client.InstallWebPlugin(ctx, request)
	if err != nil {
		return errors.Wrap(err, "could not install web plugin")
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Installed and enabled %s (%s). Reload the Web UI to use it.\n", p.Name, p.Digest)
	return err
}

func runWebPluginList(cmd *cobra.Command, _ []string) error {
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()
	plugins, err := client.ListWebPlugins(ctx)
	if err != nil {
		return errors.Wrap(err, "could not list web plugins")
	}
	if len(plugins) == 0 {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "No web plugins installed.")
		return err
	}
	output := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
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

func runWebPluginDisable(cmd *cobra.Command, args []string) error {
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
	defer cancel()
	if err := client.DisableWebPlugin(ctx, args[0]); err != nil {
		return errors.Wrap(err, "could not disable web plugin")
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Disabled %s. Reload any open pages to stop running it.\n", args[0])
	return err
}
