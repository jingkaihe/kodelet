package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jingkaihe/kodelet"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func newWebPluginSourceCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "source",
		Short: "Write out the guide and source code for building Web UI plugins",
		Long:  `Write the plugin guide, the Web UI's components and styles, the browser, service and runner extension SDK source and the Jeeves and Files examples to a new temporary folder, and print where it is. They match this version of Kodelet, unlike what is on GitHub.`,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.MkdirTemp("", "kodelet-source-")
			if err != nil {
				return errors.Wrap(err, "failed to create a folder for the source code")
			}
			if err := writeWebPluginSource(dir); err != nil {
				return errors.Wrap(err, "failed to write the source code")
			}
			fmt.Fprintln(cmd.OutOrStdout(), dir)
			return nil
		},
	}
}

// writeWebPluginSource leaves out tests and stories, which would only add noise
// to a search.
func writeWebPluginSource(dir string) error {
	return fs.WalkDir(kodelet.Source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || strings.Contains(path, ".test.") || strings.Contains(path, ".stories.") {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := fs.ReadFile(kodelet.Source, path)
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o600)
		if strings.HasPrefix(entry.Name(), "kodelet-extension-") {
			mode = 0o700
		}
		return os.WriteFile(target, data, mode)
	})
}
