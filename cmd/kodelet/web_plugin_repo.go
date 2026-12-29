package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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

// readWebPlugins reads the plugin in a folder or, if there is no such folder,
// every plugin in a GitHub repository.
func readWebPlugins(ctx context.Context, arg string) ([]webplugins.InstallRequest, error) {
	repo, ref := parseRepoRef(arg)
	if _, err := os.Stat(arg); err == nil || !webplugins.IsRepo(repo) {
		request, err := webplugins.ReadDirectory(arg)
		return []webplugins.InstallRequest{request}, err
	}
	checkout, err := plugins.CloneRepo(ctx, repo, ref)
	if err != nil {
		return nil, err
	}
	defer checkout.Close()
	requests, err := readRepoWebPlugins(ctx, checkout)
	if err == nil && len(requests) == 0 {
		err = errors.Errorf("no web plugins found in %s (expected web-plugins/<name>/plugin.json)", repo)
	}
	return requests, err
}

// readRepoWebPlugins reads and checks every web plugin in a repository.
func readRepoWebPlugins(ctx context.Context, checkout *plugins.Checkout) ([]webplugins.InstallRequest, error) {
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
	requests := make([]webplugins.InstallRequest, 0, len(dirs))
	seen := map[string]bool{}
	for _, dir := range dirs {
		request, err := webplugins.ReadDirectory(dir)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid web plugin in web-plugins/%q", filepath.Base(dir))
		}
		name := request.Manifest.Name
		if seen[name] {
			return nil, errors.Errorf("the repository has more than one web plugin named %s", name)
		}
		seen[name] = true
		request.Source = &webplugins.Source{Repo: checkout.Repo, Commit: commit}
		requests = append(requests, request)
	}
	return requests, nil
}

// printWebPluginReview shows what installing plugins would let them do.
func printWebPluginReview(out io.Writer, requests []webplugins.InstallRequest) {
	if source := requests[0].Source; source != nil {
		fmt.Fprintf(out, "Web plugins in %s at commit %s:\n", source.Repo, source.Commit)
	}
	for _, request := range requests {
		fmt.Fprintf(out, "%s\n  Browser: runs for everyone on the server, with each user's access\n", request.Manifest.Name)
		if service := request.Manifest.ServiceSummary(); service != "" {
			fmt.Fprintf(out, "  Service: %s\n", service)
		}
	}
}

// uploadWebPlugins installs plugins that the user has approved.
func uploadWebPlugins(cmd *cobra.Command, requests []webplugins.InstallRequest) error {
	client, err := remoteAdministrationClient(cmd)
	if err != nil {
		return err
	}
	force, _ := cmd.Flags().GetBool("force")
	for _, request := range requests {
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

// addRepoWebPlugins installs a repository's web plugins as part of plugin add. They
// run for everyone on a server, so unlike the rest they need approval.
func addRepoWebPlugins(cmd *cobra.Command, arg string, requests []webplugins.InstallRequest, installedOthers bool) error {
	out := cmd.OutOrStdout()
	later := "kodelet web-plugin install --trust " + arg
	if cmd.Flags().Changed("server") {
		later += " --server " + cmd.Flag("server").Value.String()
	}
	if force, _ := cmd.Flags().GetBool("force"); force {
		later += " --force"
	}
	if trust, _ := cmd.Flags().GetBool("trust"); !trust {
		printWebPluginReview(out, requests)
		if !isInteractive(cmd.InOrStdin()) {
			if !installedOthers {
				return errors.Errorf("nothing installed: review the web plugins, then run: %s", later)
			}
			fmt.Fprintf(out, "Skipped the web plugins. To install them after reviewing them, run: %s\n", later)
			return nil
		}
		server, _ := serverFlagOrConfig(cmd)
		fmt.Fprintf(out, "Install for everyone on %s? [y/N]: ", server)
		if !readConfirmation(cmd.InOrStdin()) {
			fmt.Fprintln(out, "Skipped the web plugins.")
			return nil
		}
	}
	if err := uploadWebPlugins(cmd, requests); err != nil {
		fmt.Fprintf(out, "To try the web plugins again, run: %s\n", later)
		return err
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
