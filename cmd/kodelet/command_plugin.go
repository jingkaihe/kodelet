package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/jingkaihe/kodelet/pkg/plugins"
	"github.com/jingkaihe/kodelet/pkg/version"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func addPluginCommands(root *cobra.Command) {
	discovery, err := plugins.NewDiscovery()
	if err != nil {
		return
	}
	reserved := map[string]bool{"help": true, "completion": true}
	for _, cmd := range root.Commands() {
		reserved[cmd.Name()] = true
		for _, alias := range cmd.Aliases {
			reserved[alias] = true
		}
	}
	paths := make(map[string][]string)
	for _, command := range discovery.Commands() {
		if !reserved[command.Name] {
			paths[command.Name] = append(paths[command.Name], command.Path)
		}
	}
	for name, matches := range paths {
		cmd := externalCommand(name, "Run an installed plugin command", func(_ *cobra.Command, args []string) error {
			if len(matches) > 1 {
				return errors.Errorf("multiple plugins provide %q: %s", name, strings.Join(matches, ", "))
			}
			return execCommandPlugin(matches[0], args)
		})
		root.AddCommand(cmd)
	}
}

func externalCommand(use, short string, run func(*cobra.Command, []string) error) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, DisableFlagParsing: true, RunE: run}
	cmd.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		if err := run(cmd, []string{"--help"}); err != nil {
			cmd.PrintErrln(err)
		}
	})
	return cmd
}

// Installed commands have absolute paths. Bundled commands live next to the
// real executable, even when kodelet was invoked through a symlink.
func execCommandPlugin(path string, args []string, env ...string) error {
	host, err := os.Executable()
	if err != nil {
		return err
	}
	host, err = filepath.EvalSymlinks(host)
	if err != nil {
		return err
	}
	bundled := !filepath.IsAbs(path)
	if bundled {
		path = filepath.Join(filepath.Dir(host), path)
	}
	tool := exec.Command(path, args...)
	tool.Env = append(os.Environ(), "KODELET_EXECUTABLE="+host, "KODELET_CLI_VERSION="+version.Version)
	tool.Env = append(tool.Env, env...)
	err = syscall.Exec(tool.Path, tool.Args, tool.Environ())
	if bundled && errors.Is(err, os.ErrNotExist) {
		return errors.Errorf("install %s next to %s from the same release", filepath.Base(path), host)
	}
	return errors.Wrapf(err, "could not execute %s", path)
}
