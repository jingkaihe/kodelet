// Command kodelet-command-web-plugin provides the local web plugin development tools.
package main

import (
	"context"
	"os"

	"github.com/jingkaihe/kodelet/pkg/version"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func main() {
	if err := newWebPluginCommand().Execute(); err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		os.Exit(1)
	}
}

func newWebPluginCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "kodelet-command-web-plugin",
		Short:             "Build and try Web UI plugins",
		Version:           version.Version,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			if host := os.Getenv("KODELET_CLI_VERSION"); host != "" && host != version.Version {
				return errors.Errorf("kodelet-command-web-plugin is %s; install the version matching kodelet %s", version.Version, host)
			}
			return nil
		},
	}
	if os.Getenv("KODELET_EXECUTABLE") != "" {
		cmd.Annotations = map[string]string{cobra.CommandDisplayNameAnnotation: "kodelet web-plugin"}
	}
	cmd.AddCommand(newWebPluginCheckCommand(), newWebPluginSourceCommand())
	return cmd
}
