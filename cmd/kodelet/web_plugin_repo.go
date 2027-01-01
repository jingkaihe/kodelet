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
	"slices"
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

var errNeedsTrust = errors.New("nothing was installed: review the web plugins above, then pass --trust")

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
		fmt.Fprintf(cmd.OutOrStdout(), "Fetching %s...\n", arg)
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
	if trust, _ := cmd.Flags().GetBool("trust"); !trust && !isInteractive(cmd.InOrStdin()) {
		printWebPluginReview(cmd, found)
		return errNeedsTrust
	}
	if !approveWebPlugins(cmd, found, arg) {
		return nil
	}
	if err := prepareWebPlugins(cmd, found); err != nil {
		return errors.Wrap(err, "nothing was installed")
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
func printWebPluginReview(cmd *cobra.Command, found []*webplugins.Package) {
	for _, plugin := range found {
		note := ""
		if plugin.Build != nil {
			note = "Built on this machine first, which may download packages"
		}
		describeWebPlugin(cmd, plugin.Manifest, plugin.Source, note)
	}
	fmt.Fprintln(cmd.OutOrStdout())
}

// describeWebPlugin shows what someone is asked to install or uninstall.
func describeWebPlugin(cmd *cobra.Command, manifest webplugins.Manifest, source *webplugins.Source, note string) {
	out := cmd.OutOrStdout()
	server, _ := serverFlagOrConfig(cmd)
	fmt.Fprintf(out, "\nWeb plugin: %s (from %s)\n", manifest.Name, source)
	fmt.Fprintf(out, "  • Runs for everyone on %s, with each user's access\n", server)
	if service := manifest.ServiceSummary(); service != "" {
		fmt.Fprintf(out, "  • Its service %s\n", service)
	}
	if rpc := manifest.RunnerRPCSummary(); rpc != "" {
		fmt.Fprintf(out, "  • %s (requires the global extension on each runner)\n", rpc)
	}
	if note != "" {
		fmt.Fprintf(out, "  • %s\n", note)
	}
}

// approveWebPlugins asks whether to install web plugins, since they run for everyone
// on a server. Without a terminal to ask on, it skips them unless given --trust.
func approveWebPlugins(cmd *cobra.Command, found []*webplugins.Package, arg string) bool {
	if trust, _ := cmd.Flags().GetBool("trust"); trust {
		return true
	}
	printWebPluginReview(cmd, found)
	var names []string
	for _, plugin := range found {
		names = append(names, plugin.Manifest.Name)
	}
	list := strings.Join(names, ", ")
	if confirm(cmd, "Install "+list+"?") {
		return true
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Skipped %s. To install later: kodelet web-plugin install %s\n", list, arg)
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
			commandPresenter(cmd).Warning(plugin.Manifest.Name + ": " + warning)
		}
		if plugin.Build != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Building %s...\n", plugin.Manifest.Name)
		}
		if err := plugin.Prepare(ctx, cmd.ErrOrStderr()); err != nil {
			return err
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
	fmt.Fprintln(cmd.OutOrStdout())
	for _, plugin := range found {
		plugin.Approve()
		plugin.Force, _ = cmd.Flags().GetBool("force")
		installed, err := client.InstallWebPlugin(ctx, plugin.InstallRequest)
		if err != nil {
			return errors.Wrapf(err, "could not install web plugin %s", plugin.Manifest.Name)
		}
		printInstalledWebPlugin(cmd, installed)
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
	installed = slices.DeleteFunc(installed, func(p webplugins.Installation) bool {
		return p.Source == nil || !strings.EqualFold(p.Source.Repo, repo)
	})
	if len(installed) == 0 {
		return false, nil
	}
	var names []string
	for _, p := range installed {
		names = append(names, p.Name)
		note := ""
		if savesData(p.Manifest) {
			note = "Any data its service saved is kept"
		}
		describeWebPlugin(cmd, p.Manifest, p.Source, note)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintln(out)
	list := strings.Join(names, ", ")
	if !confirm(cmd, "Uninstall "+list+"?") {
		fmt.Fprintf(out, "Kept %s. To uninstall later: kodelet web-plugin uninstall <name>\n", list)
		return true, nil
	}
	fmt.Fprintln(out)
	// Answering can outlast the first deadline.
	ctx, cancel = context.WithTimeout(cmd.Context(), webPluginRequestTimeout)
	defer cancel()
	for _, p := range installed {
		if err := client.UninstallWebPlugin(ctx, p.Name, false); err != nil {
			return true, errors.Wrapf(err, "could not uninstall web plugin %s", p.Name)
		}
		details := []string{reloadToStop}
		if savesData(p.Manifest) {
			details = append(details, keptData+p.Name)
		}
		printWebPluginDone(cmd, "Uninstalled", p.Name, details...)
	}
	return true, nil
}

// savesData reports whether a plugin's service can save data on the server.
func savesData(m webplugins.Manifest) bool {
	return m.Service != nil && m.Service.Transport == "stdio"
}
