package main

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jingkaihe/kodelet"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

//go:embed panel-source/README.md panel-source/data.json panel-source/approve.js
//go:embed panel-source/reviews/panel.html panel-source/reviews/kodelet-extension-reviews
var panelExamples embed.FS

func newPanelSourceCommand() *cobra.Command {
	return newSourceCommand(
		"Write out the guide and a working panel template",
		"Write the panel guide, injected styles and bridge, a runnable example and a fixture to a new temporary folder. Print its path. Start with README.md.",
		func(dir string) error {
			example, err := fs.Sub(panelExamples, "panel-source")
			if err != nil {
				return err
			}
			if err := writeSource(dir, example); err != nil {
				return err
			}
			return writeSource(dir, kodelet.PanelSource)
		},
	)
}

func newWebPluginSourceCommand() *cobra.Command {
	return newSourceCommand(
		"Write out the guide and source code for building Web UI plugins",
		"Write the plugin guide, the Web UI's components and styles, the browser, service and runner extension SDK source and the Jeeves and Files examples to a new temporary folder, and print where it is. They match this version of Kodelet, unlike what is on GitHub.",
		writeWebPluginSource,
	)
}

func newSourceCommand(short, long string, write func(string) error) *cobra.Command {
	return &cobra.Command{
		Use:   "source",
		Short: short,
		Long:  long,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.MkdirTemp("", "kodelet-source-")
			if err != nil {
				return errors.Wrap(err, "failed to create a folder for the source code")
			}
			if err := write(dir); err != nil {
				_ = os.RemoveAll(dir)
				return errors.Wrap(err, "failed to write the source code")
			}
			fmt.Fprintln(cmd.OutOrStdout(), dir)
			return nil
		},
	}
}

func writeWebPluginSource(dir string) error {
	return writeSource(dir, kodelet.Source)
}

// Leave out tests and stories, which would only add noise to a search.
func writeSource(dir string, source fs.FS) error {
	return fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || strings.Contains(path, ".test.") || strings.Contains(path, ".stories.") {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := fs.ReadFile(source, path)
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
