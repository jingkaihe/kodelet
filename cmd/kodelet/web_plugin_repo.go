package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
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
	dirs, err := checkout.WebPluginDirs()
	if err != nil || len(dirs) == 0 {
		return nil, err
	}
	if !webplugins.IsRepo(checkout.Repo) {
		return nil, errors.New("name the repository as owner/repo to install its web plugins")
	}
	commit, err := checkout.Commit(ctx)
	if err != nil {
		return nil, err
	}
	found := make([]*webplugins.Package, 0, len(dirs))
	seen := map[string]bool{}
	for _, dir := range dirs {
		plugin, err := webplugins.ReadDirectory(dir)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid web plugin in web-plugins/%q", filepath.Base(dir))
		}
		name := plugin.Manifest.Name
		if seen[name] {
			return nil, errors.Errorf("the repository has more than one web plugin named %s", name)
		}
		seen[name] = true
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
		if build := plugin.Build; build != nil {
			sources := strconv.QuoteToASCII(build.Index)
			if build.Server != "" {
				sources += " and " + strconv.QuoteToASCII(build.Server)
			}
			fmt.Fprintf(out, "  Build: bundles %s on this machine, after downloading any packages it uses\n", sources)
		}
		if warning := plugin.Warning(); warning != "" {
			fmt.Fprintf(out, "  Warning: %s\n", warning)
		}
	}
}

// prepareWebPlugins builds plugins that the user has approved, before anything is
// installed.
func prepareWebPlugins(cmd *cobra.Command, found []*webplugins.Package) error {
	// Builds run in their own process group, which Ctrl+C doesn't reach.
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	out := cmd.OutOrStdout()
	for _, plugin := range found {
		if warning := plugin.Warning(); warning != "" {
			fmt.Fprintf(out, "Warning: %s: %s\n", plugin.Manifest.Name, warning)
		}
		if plugin.Build != nil {
			fmt.Fprintf(out, "Building %s...\n", plugin.Manifest.Name)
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
	force, _ := cmd.Flags().GetBool("force")
	for _, plugin := range found {
		request := plugin.InstallRequest
		request.Approve()
		request.Force = force
		ctx, cancel := context.WithTimeout(cmd.Context(), webPluginRequestTimeout)
		installed, err := client.InstallWebPlugin(ctx, request)
		cancel()
		if err != nil {
			return errors.Wrapf(err, "could not install web plugin %s", request.Manifest.Name)
		}
		printInstalledWebPlugin(cmd.OutOrStdout(), installed)
	}
	return nil
}

// webPluginInstallCommand is what installs only a repository's web plugins later.
func webPluginInstallCommand(cmd *cobra.Command, arg string) string {
	later := "kodelet web-plugin install --trust " + arg
	if cmd.Flags().Changed("server") {
		later += " --server " + cmd.Flag("server").Value.String()
	}
	if force, _ := cmd.Flags().GetBool("force"); force {
		later += " --force"
	}
	return later
}

// approveWebPlugins asks whether plugin add may install a repository's web plugins.
// They run for everyone on a server, so unlike the rest they need approval.
func approveWebPlugins(cmd *cobra.Command, arg string, found []*webplugins.Package) bool {
	if trust, _ := cmd.Flags().GetBool("trust"); trust {
		return true
	}
	out := cmd.OutOrStdout()
	printWebPluginReview(out, found)
	if !isInteractive(cmd.InOrStdin()) {
		fmt.Fprintf(out, "Skipped the web plugins. To install them after reviewing them, run: %s\n", webPluginInstallCommand(cmd, arg))
		return false
	}
	server, _ := serverFlagOrConfig(cmd)
	fmt.Fprintf(out, "Install for everyone on %s? [y/N]: ", server)
	if !readConfirmation(cmd.InOrStdin()) {
		fmt.Fprintln(out, "Skipped the web plugins.")
		return false
	}
	return true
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
	if !isInteractive(cmd.InOrStdin()) {
		fmt.Fprintln(out, "They were kept because everyone on the server uses them. To uninstall one, run: kodelet web-plugin uninstall <name>")
		return true, nil
	}
	fmt.Fprint(out, "Uninstall them for everyone, keeping their services' data? [y/N]: ")
	if !readConfirmation(cmd.InOrStdin()) {
		fmt.Fprintln(out, "Kept the web plugins.")
		return true, nil
	}
	for _, name := range names {
		// Answering the prompt can outlast the deadline for listing them.
		ctx, cancel := context.WithTimeout(cmd.Context(), webPluginRequestTimeout)
		err := client.UninstallWebPlugin(ctx, name, false)
		cancel()
		if err != nil {
			return true, errors.Wrapf(err, "could not uninstall web plugin %s", name)
		}
		fmt.Fprintf(out, "Uninstalled %s. Reload any open pages to stop running it.\n", name)
	}
	return true, nil
}

// knowsServer reports whether a server is configured or runs on this machine.
func knowsServer(cmd *cobra.Command) bool {
	if _, configured := serverFlagOrConfig(cmd); configured {
		return true
	}
	directory, err := localServerDirectory()
	if err != nil {
		return false
	}
	_, err = readLocalServerConnection(directory)
	return err == nil
}
