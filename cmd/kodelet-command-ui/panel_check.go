package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
)

type panelFlags struct {
	extension, template, fixture, script string
	check                                panels.CheckOptions
}

func newPanelCheckCommand() *cobra.Command {
	var flags panelFlags
	cmd := &cobra.Command{
		Use:   "check [file.html]",
		Short: "Try a panel or an extension template in a disposable project",
		Long: `Open an HTML file in the same Chrome sandbox as panel_check. Print a JSON report and the path of a PNG. No sign-in, live project or model is needed.

Instead of a file, pass --extension to discover a template, add it to a temporary project and inspect its collections and filtered sidebar. Only use trusted code: the extension runs as you, outside the browser sandbox. Pass a self-contained executable or a directory with one kodelet-extension-<name> launcher and its dependencies.

A fixture is a JSON object such as {"tasks":[{"id":"a","data":{"title":"Ship"}}]}. Without a fixture the panel starts empty. A script is the body of an async function in the panel. Its result and simulated changes are reported. Template changes are also checked against the disposable project's schemas and sidebar. No changes are kept.

Review the screenshot. Try both a narrow panel beside chat and a wide page on its own. Requires Chrome or Chromium (KODELET_BROWSER_EXECUTABLE).`,
		Example: `  kodelet panel check ./board.html --width 360 --dark --beside-chat
  kodelet panel check ./board.html --fixture data.json --script try.js
  kodelet panel check --extension ./my-extension --template board --fixture data.json --item a`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (len(args) == 1) == (flags.extension != "") {
				return errors.New("pass either an HTML file or --extension")
			}
			if flags.extension == "" && flags.template != "" {
				return errors.New("--template requires --extension")
			}
			return flags.run(cmd, args)
		},
	}
	f := cmd.Flags()
	f.StringVar(&flags.extension, "extension", "", "Run this trusted extension executable or directory as you")
	f.StringVar(&flags.template, "template", "", "Template name or ID (required if there is more than one)")
	f.StringVar(&flags.fixture, "fixture", "", "JSON file mapping collections to arrays of {id, data}")
	f.StringVar(&flags.script, "script", "", "JavaScript file to run in the panel once it has loaded")
	f.StringVar(&flags.check.Item, "item", "", "Open an item link (with a sidebar, select one of its visible rows)")
	f.StringArrayVar(&flags.check.Sites, "site", nil, "Allow an HTTPS host for this check only (repeatable)")
	f.IntVar(&flags.check.Width, "width", 720, "Panel width in pixels (200–2000)")
	f.BoolVar(&flags.check.BesideChat, "beside-chat", false, "Show a sample chat next to the panel")
	f.BoolVar(&flags.check.Dark, "dark", false, "Use the dark theme")
	f.String("out", "", "Folder for the screenshot (default: a new temporary folder)")
	return cmd
}

type panelReport struct {
	panels.CheckReport
	Screenshot   string                    `json:"screenshot"`
	Template     string                    `json:"template,omitempty"`
	Collections  []string                  `json:"collections,omitempty"`
	Sidebar      []projects.SidebarSection `json:"sidebar,omitempty"`
	SidebarAfter []projects.SidebarSection `json:"sidebar_after,omitempty"`
}

func (flags panelFlags) run(cmd *cobra.Command, args []string) error {
	options := flags.check
	if options.Width < 200 || options.Width > 2000 {
		return errors.New("--width must be between 200 and 2000")
	}
	sites, err := panels.NormalizeSites(options.Sites)
	if err != nil {
		return err
	}
	options.Sites = sites
	if flags.script != "" {
		code, err := os.ReadFile(flags.script)
		if err != nil {
			return errors.Wrap(err, "failed to read the script")
		}
		options.Script = string(code)
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	workspace, err := os.MkdirTemp("", "kodelet-panel-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workspace)
	options.Scope.CWD = workspace
	var template *panels.Template
	var report panelReport
	if flags.extension != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "Running %s as you, outside the panel sandbox.\n", flags.extension)
		template, err = trialTemplate(ctx, workspace, flags.extension, flags.template)
		if err != nil {
			return err
		}
		declared, err := panels.NormalizeSites(template.Sites)
		if err != nil {
			return err
		}
		for _, site := range sites {
			if !slices.Contains(declared, site) {
				return errors.Errorf("template %s does not declare site %q", template.ID, site)
			}
		}
		report.Template = template.ID
		options.HTML = []byte(template.HTML)
	} else {
		options.HTML, _, err = panels.ReadFile(args[0])
		if err != nil {
			return err
		}
	}
	project, err := newPanelProject(ctx, workspace, template, flags.fixture, &report)
	if err != nil {
		return err
	}
	defer project.close()
	if len(report.Sidebar) > 0 && options.Item != "" && !slices.ContainsFunc(report.Sidebar[0].Rows, func(row projects.SidebarRow) bool {
		return row.ID == options.Item
	}) {
		return errors.Errorf("item %q is not in the filtered sidebar; check --fixture or omit --item to see the rows", options.Item)
	}
	options.Load = project.load
	chrome, err := checkBrowser()
	if err != nil {
		return err
	}
	manager := browser.NewManager(ctx, browser.Config{Executable: chrome})
	defer manager.Close()
	check, screenshot, err := panels.Check(ctx, manager, options)
	if err != nil {
		return err
	}
	report.CheckReport = check
	if template != nil && len(check.Changes) > 0 {
		if err := project.replay(ctx, check.Changes); err != nil {
			report.Errors = append(report.Errors, err.Error())
		}
		report.SidebarAfter, err = project.sidebar(ctx)
		if err != nil {
			return err
		}
	}
	dir, err := screenshotDirectory(cmd, "panel")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "panel-*.png")
	if err != nil {
		return err
	}
	report.Screenshot = file.Name()
	_, writeErr := file.Write(screenshot)
	if err := file.Close(); err != nil {
		return err
	}
	if writeErr != nil {
		return writeErr
	}
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return err
	}
	if len(report.Errors) > 0 || len(report.Blocked) > 0 {
		return errors.New("panel check reported errors or blocked resources")
	}
	return nil
}
