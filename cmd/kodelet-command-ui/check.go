package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet/cmd/internal/localserver"
	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/jingkaihe/kodelet/pkg/presenter"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/jingkaihe/kodelet/pkg/webplugins/trial"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

func newWebPluginCheckCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check <dir>",
		Short: "Try a Web UI plugin on a temporary server, with screenshots",
		Long: `Build a plugin and open it in headless Chrome on a temporary server, without touching your own server or needing its credentials. This runs the plugin's code on this machine, including its local service.

It reports the slots, themes and workspace panels that the plugin added and any errors. Screenshots show a new chat, a sample chat, a dark theme and a phone. A plugin with themes is shown in each of them. Up to four panels are opened on desktop and phone. Look at the screenshots: many mistakes are only visible there.

For runnerRpc, pass --extension with the reviewed companion directory. This copies and runs native code as you on the temporary runner. It is not sandboxed. Without this flag no companion is installed. Use --fixture to copy a small folder of test data into the runner workspace instead of the sample files.

Use --script to do what a user would. Each script is the body of an async function that runs in the page, on the sample chat, after a fresh load. Browser storage and the plugin's service keep their data between scripts, so a second one can check what the first one saved. What a script returns is printed, and a screenshot is saved when it ends. Scripts can use:

  await click('Send')              click a control by its accessible name, or how that starts
  await openPanel('files')         open by registration ID and return the visible panel element
  await type('hello')              fill the message box; pass a field to fill another
  await send('hello')              send a message and wait for the turn to end
  await until(() => value, 5000)   wait for something, up to 5 seconds by default
  controls('Save')                 the visible controls with a name
  await sleep(ms), nameOf(element), and the page's own document and window

A scripted model answers every chat, including the plugin's own. It sends a sample reply, unless the message has "` + trial.UseTools + `" (two commands, one of which fails), "` + trial.ReplySlowly + `" (3 seconds) or "` + trial.Fail + `".

Needs Chrome or Chromium. Set KODELET_BROWSER_EXECUTABLE if it is not found.`,
		Example: `  kodelet web-plugin check ./notes
  kodelet web-plugin check ./notes --script open.js --script after-reload.js --out /tmp/notes
  kodelet web-plugin check web-plugins/files --extension extensions/files --fixture ./samples`,
		Args: cobra.ExactArgs(1),
		RunE: runWebPluginCheck,
	}
	cmd.Flags().StringArray("script", nil, "JavaScript file to run on the sample chat (can be repeated)")
	cmd.Flags().String("extension", "", "Copy and run this trusted runnerRpc companion directory on the temporary runner")
	cmd.Flags().String("fixture", "", "Copy this test directory into the temporary workspace instead of sample files")
	cmd.Flags().String("out", "", "Folder for the screenshots (default: a new temporary folder)")
	cmd.Flags().Int("width", 1280, "Page width in pixels")
	return cmd
}

func runWebPluginCheck(cmd *cobra.Command, args []string) error {
	plugin, err := webplugins.ReadDirectory(args[0])
	if err != nil {
		return err
	}
	if plugin.Manifest.Service != nil && plugin.Manifest.Service.Transport == "http" {
		return errors.New("check can't reach a plugin's HTTP service; try the plugin on a test server instead")
	}
	extension, _ := cmd.Flags().GetString("extension")
	fixture, _ := cmd.Flags().GetString("fixture")
	if extension != "" && plugin.Manifest.RunnerRPC == nil {
		return errors.New("--extension requires a runnerRpc binding in plugin.json")
	}
	width, _ := cmd.Flags().GetInt("width")
	if width < 320 || width > 2560 {
		return errors.New("--width must be between 320 and 2560")
	}
	options := trial.Options{Width: width}
	files, _ := cmd.Flags().GetStringArray("script")
	for _, file := range files {
		code, err := os.ReadFile(file)
		if err != nil {
			return errors.Wrap(err, "failed to read the script")
		}
		options.Scripts = append(options.Scripts, trial.Script{Name: filepath.Base(file), Code: string(code)})
	}
	chrome, err := checkBrowser()
	if err != nil {
		return err
	}
	options.Dir, err = screenshotDirectory(cmd, plugin.Manifest.Name)
	if err != nil {
		return err
	}

	// Ctrl+C doesn't reach the server and Chrome in their own process groups.
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if warning := plugin.Warning(); warning != "" {
		presenter.NewWithOptions(cmd.OutOrStdout(), cmd.ErrOrStderr(), presenter.ColorAuto).Warning(plugin.Manifest.Name + ": " + warning)
	}
	if binding := plugin.Manifest.RunnerRPC; binding != nil {
		if extension == "" {
			fmt.Fprintf(cmd.OutOrStdout(), "No companion installed. Pass --extension <directory> to exercise %s.\n", binding.Extension)
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "Running %s as %s on the temporary runner.\n", extension, binding.Extension)
		}
	}
	if plugin.Build != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "Building %s...\n", plugin.Manifest.Name)
	}
	if err := plugin.Prepare(ctx, cmd.ErrOrStderr()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	server, err := startTrialServer(ctx, plugin.Manifest, extension, fixture)
	if err != nil {
		return err
	}
	defer server.stop()
	if options.Chat, err = server.addSamples(ctx, plugin); err != nil {
		return err
	}
	options.URL, options.SignInURL = server.connection.URL, localserver.URLWithToken(server.connection.URL, server.token)
	options.Browser = browser.NewManager(ctx, browser.Config{Executable: chrome})
	defer options.Browser.Close()
	options.Bundle = plugin.Bundle
	report, err := trial.Run(ctx, options)
	if err != nil {
		return errors.Wrap(err, "could not try the plugin")
	}
	printTrialReport(cmd, plugin.Manifest.Name, report)
	if report.Failed() {
		return errors.Errorf("%s has errors", plugin.Manifest.Name)
	}
	return nil
}

func screenshotDirectory(cmd *cobra.Command, name string) (string, error) {
	dir, err := cmd.Flags().GetString("out")
	if err != nil {
		return "", err
	}
	if dir == "" {
		dir, err = os.MkdirTemp("", "kodelet-"+name+"-")
	} else {
		err = os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		return "", errors.Wrap(err, "failed to create the screenshot folder")
	}
	return filepath.Abs(dir)
}

func checkBrowser() (string, error) {
	if path := os.Getenv("KODELET_BROWSER_EXECUTABLE"); path != "" {
		return path, nil
	}
	names := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"}
	if runtime.GOOS == "darwin" {
		names = append([]string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}, names...)
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("Chrome was not found; install it, or set KODELET_BROWSER_EXECUTABLE to Chrome or Chromium")
}

func printTrialReport(cmd *cobra.Command, name string, report trial.Report) {
	out := cmd.OutOrStdout()
	list := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(out, "\n%s:\n", title)
		for _, item := range items {
			fmt.Fprintln(out, "  "+strings.ReplaceAll(item, "\n", "\n  "))
		}
	}
	if report.Error != "" {
		list("Failed", []string{report.Error})
	} else {
		fmt.Fprintf(out, "\n%s loaded.\n", name)
		added := []string{"slots: " + orNone(report.Slots), "themes: " + orNone(report.Themes), "panels: " + orNone(report.Panels)}
		fmt.Fprintf(out, "  Added %s\n", strings.Join(added, "; "))
	}
	failure, _, _ := strings.Cut(report.Error, "\n")
	list("Other errors in the console", slices.DeleteFunc(report.Console, func(message string) bool {
		return failure != "" && strings.Contains(message, failure)
	}))
	list("Layout problems", report.Problems)
	for _, script := range report.Scripts {
		if script.Error != "" {
			list(script.Name+" stopped", []string{script.Error})
		} else if script.Result != "" {
			list(script.Name+" returned", []string{script.Result})
		} else {
			fmt.Fprintf(out, "\n%s finished.\n", script.Name)
		}
	}
	list("Now look at these. Text that is too large, clashing colors and bad spacing show up nowhere else", report.Screenshots)
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
