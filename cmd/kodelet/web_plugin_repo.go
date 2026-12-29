package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet/pkg/plugins"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const webPluginRequestTimeout = 30 * time.Second

// isInteractive reports whether someone can answer a prompt. Tests replace it.
var isInteractive = func(input io.Reader) bool {
	file, ok := input.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// confirm asks a question. Without a terminal to ask on, the answer is no.
func confirm(cmd *cobra.Command, question string) bool {
	if !isInteractive(cmd.InOrStdin()) {
		return false
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s [y/N]: ", question)
	return readConfirmation(cmd.InOrStdin())
}

// installWebPlugins installs the plugin in a folder or, if there is no such folder,
// every plugin in a GitHub repository.
func installWebPlugins(cmd *cobra.Command, arg string) error {
	var found []*webplugins.Package
	repo, ref := parseRepoRef(arg)
	if _, err := os.Stat(arg); err == nil || !webplugins.IsRepo(repo) {
		plugin, err := webplugins.ReadDirectory(arg)
		if err != nil {
			return err
		}
		found = append(found, plugin)
	} else {
		checkout, err := plugins.CloneRepo(cmd.Context(), repo, ref)
		if err != nil {
			return err
		}
		defer checkout.Close()
		found, err = readRepoWebPlugins(cmd.Context(), checkout)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return errors.Errorf("no web plugins found in %s (expected web-plugins/<name>/plugin.json)", repo)
		}
	}
	if trust, _ := cmd.Flags().GetBool("trust"); !trust {
		printWebPluginReview(cmd.OutOrStdout(), found)
		return errors.New("not installed: review the plugin, then pass --trust")
	}
	if err := prepareWebPlugins(cmd, found); err != nil {
		return err
	}
	return uploadWebPlugins(cmd, found)
}

// readRepoWebPlugins reads and checks every web plugin in a repository, without
// building any.
func readRepoWebPlugins(ctx context.Context, checkout *plugins.Checkout) ([]*webplugins.Package, error) {
	manifests, err := fs.Glob(os.DirFS(checkout.Dir), "web-plugins/*/plugin.json")
	if err != nil || len(manifests) == 0 {
		return nil, err
	}
	commit, err := checkout.Commit(ctx)
	if err != nil {
		return nil, err
	}
	var found []*webplugins.Package
	for _, manifest := range manifests {
		dir := path.Dir(manifest)
		plugin, err := webplugins.ReadDirectory(filepath.Join(checkout.Dir, dir))
		if err != nil {
			return nil, errors.Wrapf(err, "invalid web plugin in %+q", dir)
		}
		plugin.Source = &webplugins.Source{Repo: checkout.Repo, Commit: commit}
		found = append(found, plugin)
	}
	return found, nil
}

// printWebPluginReview shows what installing plugins would let them do.
func printWebPluginReview(out io.Writer, found []*webplugins.Package) {
	if source := found[0].Source; source != nil {
		fmt.Fprintf(out, "Web plugins in %s at commit %s:\n", source.Repo, source.Commit)
	}
	for _, plugin := range found {
		fmt.Fprintf(out, "%s\n  Browser: runs for everyone on the server, with each user's access\n", plugin.Manifest.Name)
		if service := plugin.Manifest.ServiceSummary(); service != "" {
			fmt.Fprintf(out, "  Service: %s\n", service)
		}
		if plugin.Build != nil {
			fmt.Fprintln(out, "  Build: bundles its source code on this machine, after downloading any packages it uses")
		}
	}
}

// approveWebPlugins asks whether plugin add may install a repository's web plugins.
// They run for everyone on a server, so unlike the rest they need approval.
func approveWebPlugins(cmd *cobra.Command, found []*webplugins.Package) bool {
	if trust, _ := cmd.Flags().GetBool("trust"); trust {
		return true
	}
	printWebPluginReview(cmd.OutOrStdout(), found)
	server, _ := serverFlagOrConfig(cmd)
	if confirm(cmd, "Install for everyone on "+server+"?") {
		return true
	}
	fmt.Fprintln(cmd.OutOrStdout(), "Skipped the web plugins. To install them later, use kodelet web-plugin install --trust.")
	return false
}

// prepareWebPlugins builds plugins that the user has approved, before anything is
// installed.
func prepareWebPlugins(cmd *cobra.Command, found []*webplugins.Package) error {
	// Builds run in their own process group, which Ctrl+C doesn't reach.
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for _, plugin := range found {
		if warning := plugin.Warning(); warning != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "Warning: %s: %s\n", plugin.Manifest.Name, warning)
		}
		if plugin.Build != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Building %s...\n", plugin.Manifest.Name)
		}
		if err := plugin.Prepare(ctx, cmd.ErrOrStderr()); err != nil {
			return errors.Wrap(err, "nothing was installed")
		}
	}
	return nil
}

// uploadWebPlugins installs plugins that the user has approved.
func uploadWebPlugins(cmd *cobra.Command, found []*webplugins.Package) error {
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), time.Duration(len(found))*webPluginRequestTimeout)
	defer cancel()
	for _, plugin := range found {
		plugin.Approve()
		plugin.Force, _ = cmd.Flags().GetBool("force")
		installed, err := client.InstallWebPlugin(ctx, plugin.InstallRequest)
		if err != nil {
			return errors.Wrapf(err, "could not install web plugin %s", plugin.Manifest.Name)
		}
		printInstalledWebPlugin(cmd.OutOrStdout(), installed)
	}
	return nil
}

// removeRepoWebPlugins offers to uninstall the web plugins that came from a
// repository, and reports whether there were any.
func removeRepoWebPlugins(cmd *cobra.Command, repo string) (bool, error) {
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), webPluginRequestTimeout)
	defer cancel()
	installed, err := client.ListWebPlugins(ctx)
	if err != nil {
		return false, err
	}
	var names []string
	for _, p := range installed {
		if p.Source != nil && strings.EqualFold(p.Source.Repo, repo) {
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return false, nil
	}
	out := cmd.OutOrStdout()
	server, _ := serverFlagOrConfig(cmd)
	fmt.Fprintf(out, "Web plugins from %s on %s: %s\n", repo, server, strings.Join(names, ", "))
	if !confirm(cmd, "Uninstall them for everyone, keeping their services' data?") {
		fmt.Fprintln(out, "Kept the web plugins. To uninstall one, use kodelet web-plugin uninstall <name>.")
		return true, nil
	}
	// Answering can outlast the first deadline.
	ctx, cancel = context.WithTimeout(cmd.Context(), webPluginRequestTimeout)
	defer cancel()
	for _, name := range names {
		if err := client.UninstallWebPlugin(ctx, name, false); err != nil {
			return true, errors.Wrapf(err, "could not uninstall web plugin %s", name)
		}
		fmt.Fprintf(out, "Uninstalled %s. Reload any open pages to stop running it.\n", name)
	}
	return true, nil
}
