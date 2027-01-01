package main

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func init() {
	panel := &cobra.Command{
		Use:   "panel",
		Short: "Build and try project panels and extension templates",
		Long:  "Run 'kodelet panel source' for the guide and a working example. Try a single HTML file or a trusted extension template locally with 'kodelet panel check'. Neither command publishes to a project. For workspace panels, use 'kodelet web-plugin'.",
	}
	panel.AddCommand(
		externalCommand("source", "Write out the guide and a working panel template", execUITool),
		externalCommand("check [file.html]", "Try a panel or an extension template in a disposable project", execUITool),
	)
	rootCmd.AddCommand(panel)
}

func execUITool(cmd *cobra.Command, args []string) error {
	return execCommandPlugin("kodelet-command-ui", append([]string{cmd.Parent().Name(), cmd.Name()}, args...),
		"KODELET_BROWSER_EXECUTABLE="+viper.GetString("browser.executable"),
	)
}
