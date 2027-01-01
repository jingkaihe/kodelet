// Command kodelet-command-ui provides the local panel and web plugin authoring tools.
package main

import (
	"context"
	"os"

	"github.com/jingkaihe/kodelet/pkg/version"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func main() {
	if err := newUICommand().Execute(); err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		os.Exit(1)
	}
}

func newUICommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "kodelet-command-ui",
		Short:             "Build and try project panels and Web UI plugins",
		Version:           version.Version,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			if host := os.Getenv("KODELET_CLI_VERSION"); host != "" && host != version.Version {
				return errors.Errorf("kodelet-command-ui is %s; install the version matching kodelet %s", version.Version, host)
			}
			return nil
		},
	}
	if os.Getenv("KODELET_EXECUTABLE") != "" {
		cmd.Annotations = map[string]string{cobra.CommandDisplayNameAnnotation: "kodelet"}
	}
	plugin := &cobra.Command{Use: "web-plugin", Short: "Build and try Web UI plugins"}
	plugin.AddCommand(newWebPluginCheckCommand(), newWebPluginSourceCommand())
	panel := &cobra.Command{Use: "panel", Short: "Build and try project panels and extension templates"}
	panel.AddCommand(newPanelCheckCommand(), newPanelSourceCommand())
	cmd.AddCommand(plugin, panel)
	return cmd
}
