package tools

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jingkaihe/kodelet/pkg/browser"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jingkaihe/kodelet/pkg/projects"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/pkg/errors"
	"golang.org/x/sys/unix"
)

// Names of the tools offered to a project's own conversations, but not to
// their subagents.
const (
	PanelGetToolName   = "panel_get"
	PanelApplyToolName = "panel_apply"
	PanelCheckToolName = "panel_check"
)

//go:embed panel_guide.md
var panelGuide string

// PanelGetInput selects a panel to read.
type PanelGetInput struct {
	Name    string `json:"name,omitempty" jsonschema:"description=The panel to read. Omit it to list the project's panels and get the guide for writing one."`
	Version int64  `json:"version,omitempty" jsonschema:"description=An earlier version. The current one by default."`
	Path    string `json:"path,omitempty" jsonschema:"description=Write the panel's HTML to this new file\\, relative to the workspace or absolute. Existing files are not overwritten."`
}

// PanelApplyInput publishes a panel from a file.
type PanelApplyInput struct {
	Name    string   `json:"name" jsonschema:"description=The panel's name in links: lowercase letters\\, numbers and dashes."`
	Path    string   `json:"path" jsonschema:"description=The HTML file to publish\\, relative to the workspace or absolute."`
	Version int64    `json:"version,omitempty" jsonschema:"description=The current version you read. Omit it only for a new panel."`
	Title   *string  `json:"title,omitempty" jsonschema:"description=Shown to users. Required for a new panel."`
	Icon    *string  `json:"icon,omitempty" jsonschema:"enum=board,enum=calendar,enum=chart,enum=checklist,enum=code,enum=database,enum=diagram,enum=document,enum=flask,enum=image,enum=list,enum=map,enum=note,enum=panel,enum=table,enum=timeline"`
	Sites   []string `json:"sites,omitempty" jsonschema:"description=Every HTTPS host that the panel loads from\\, such as cdn.jsdelivr.net. The user must approve new ones. Omit it to keep the current list; [] clears it."`
	Note    string   `json:"note,omitempty" jsonschema:"description=What changed\\, in one short sentence."`
}

// PanelCheckInput tries a file before it is published.
type PanelCheckInput struct {
	Path   string   `json:"path" jsonschema:"description=The HTML file to try\\, relative to the workspace or absolute."`
	Sites  []string `json:"sites,omitempty" jsonschema:"description=The HTTPS hosts that the panel loads from."`
	Script string   `json:"script,omitempty" jsonschema:"description=JavaScript to run in the panel once it has loaded\\, for example to click a button. It can await\\, and what it returns is reported."`
	Width  int      `json:"width,omitempty" jsonschema:"description=The panel's width in pixels\\, 720 by default. Beside a chat it is often about 400."`
	Dark   bool     `json:"dark,omitempty" jsonschema:"description=Use the dark theme."`
}

// PanelGetOutput lists a project's panels, or describes one.
type PanelGetOutput struct {
	Panels []projects.Panel      `json:"panels,omitempty"`
	Guide  string                `json:"guide,omitempty"`
	Panel  *projects.Panel       `json:"panel,omitempty"`
	Errors []projects.PanelError `json:"errors,omitempty"`
	Path   string                `json:"path,omitempty"`
}

// PanelCheckOutput reports what a panel did when it was tried.
type PanelCheckOutput struct {
	Errors  []string        `json:"errors"`
	Blocked []string        `json:"blocked"`
	Changes []any           `json:"changes"`
	Result  json.RawMessage `json:"result,omitempty"`
	Note    string          `json:"note,omitempty"`
}

// panelTools returns the tools that read, try and publish panels. A panel's
// HTML is always a file, which an agent edits with its ordinary tools.
func panelTools(chrome panels.Browser) []tooltypes.Tool {
	return []tooltypes.Tool{
		&projectTool[PanelGetInput, PanelGetOutput]{
			name:  PanelGetToolName,
			short: "List the project's panels with the guide for writing one, or read a panel into a file.",
			description: `Read the panels of this conversation's project. A panel is a web page saved to the project, such as a board, a timeline or a diagram, that shows and changes the project's shared data.

Without arguments this lists the panels and returns the guide for writing one. Read the guide before you write or change a panel. With a name it describes one panel, with the errors that it reported to its users; add path to get its HTML as a file to edit.`,
			untrusted: true,
			run:       getPanel,
			summarize: func(input PanelGetInput, output PanelGetOutput) string {
				if input.Name == "" {
					return "Looked at " + count(len(output.Panels), "panel")
				}
				return "Read the panel " + input.Name
			},
		},
		&projectTool[PanelCheckInput, PanelCheckOutput]{
			name:  PanelCheckToolName,
			short: "Try a panel's HTML file in a real browser and see a screenshot.",
			description: `Try a panel's HTML file in the runner's Chrome, in the same sandbox and with a copy of the project's data. Changes that the panel makes are reported but not saved.

Returns a screenshot, the errors, the addresses that the sandbox blocked, and the changes. Use script to try what a user would do. Check a panel, and look at the screenshot, before you publish it.`,
			run: func(ctx context.Context, state tooltypes.State, input PanelCheckInput) (projectAnswer, error) {
				return checkPanel(ctx, state, chrome, input)
			},
			summarize: func(input PanelCheckInput, output PanelCheckOutput) string {
				if problems := len(output.Errors) + len(output.Blocked); problems > 0 {
					return "Tried " + filepath.Base(input.Path) + " and found " + count(problems, "problem")
				}
				return "Tried " + filepath.Base(input.Path)
			},
		},
		&projectTool[PanelApplyInput, projects.PanelApplyResult]{
			name:  PanelApplyToolName,
			short: "Publish an HTML file as a panel of the project.",
			description: `Publish an HTML file as a panel of this conversation's project, or as the next version of one. Make a panel only when the user asks for one.

Users can open it from the panel's icon beside any chat in the project, and can go back to an earlier version. If needs_approval lists sites, tell the user that the panel asks them to allow those when they open it.`,
			run: applyPanel,
			summarize: func(input PanelApplyInput, output projects.PanelApplyResult) string {
				if output.Version == 1 {
					return "Published the panel " + input.Name
				}
				return "Published a new version of " + input.Name
			},
		},
	}
}

func panelPath(state tooltypes.State, path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("path is required")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(state.WorkingDirectory(), path)
	}
	return path, nil
}

// readPanel reads an HTML file within the limits of a panel.
func readPanel(state tooltypes.State, path string) (html, compressed []byte, err error) {
	path, err = panelPath(state, path)
	if err != nil {
		return nil, nil, err
	}
	// Reject a pipe using its descriptor, without waiting for a writer.
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to open the panel")
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, nil, errors.New("path must be an HTML file")
	}
	html, err = io.ReadAll(io.LimitReader(file, panels.MaxHTMLBytes+1))
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to read the panel")
	}
	compressed, err = panels.Compress(html)
	return html, compressed, err
}

func getPanel(ctx context.Context, state tooltypes.State, input PanelGetInput) (projectAnswer, error) {
	if input.Name == "" && (input.Path != "" || input.Version != 0) {
		return projectAnswer{}, errors.New("name the panel to read")
	}
	path := ""
	if input.Path != "" {
		var err error
		if path, err = panelPath(state, input.Path); err != nil {
			return projectAnswer{}, err
		}
	}
	reply, err := callProject(ctx, projects.PanelGetRequest{Name: input.Name, Version: input.Version, HTML: path != ""})
	if err != nil || reply.Error != "" {
		return projectAnswer{reply: reply}, err
	}
	var found projects.PanelGetResult
	if err := json.Unmarshal(reply.Result, &found); err != nil {
		return projectAnswer{}, errors.Wrap(err, "invalid answer from the daemon")
	}
	output := PanelGetOutput{Panels: found.Panels, Panel: found.Panel, Errors: found.Errors}
	if input.Name == "" {
		output.Guide = panelGuide
	}
	if path != "" {
		html, err := panels.Decompress(found.HTML)
		if err != nil {
			return projectAnswer{}, err
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return projectAnswer{}, errors.Wrap(err, "failed to create the file")
		}
		_, writeErr := file.Write(html)
		if closeErr := file.Close(); writeErr != nil || closeErr != nil {
			return projectAnswer{}, errors.New("failed to write the panel's HTML")
		}
		output.Path = path
	}
	return answerWith(output, nil)
}

func applyPanel(ctx context.Context, state tooltypes.State, input PanelApplyInput) (projectAnswer, error) {
	_, compressed, err := readPanel(state, input.Path)
	if err != nil {
		return projectAnswer{}, err
	}
	reply, err := callProject(ctx, projects.PanelApplyRequest{
		Name: input.Name, Version: input.Version, Title: input.Title, Icon: input.Icon,
		Sites: input.Sites, Note: input.Note, HTML: compressed,
	})
	return projectAnswer{reply: reply}, err
}

func checkPanel(ctx context.Context, state tooltypes.State, chrome panels.Browser, input PanelCheckInput) (projectAnswer, error) {
	html, _, err := readPanel(state, input.Path)
	if err != nil {
		return projectAnswer{}, err
	}
	sites, err := panels.NormalizeSites(input.Sites)
	if err != nil {
		return projectAnswer{}, err
	}
	if chrome == nil || !chrome.Enabled() {
		return answerWith(PanelCheckOutput{
			Errors: []string{}, Blocked: []string{}, Changes: []any{},
			Note: "This runner has no Chrome, so only the file's size and sites were checked. Ask the user to look at the panel after you publish it.",
		}, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	report, screenshot, err := panels.Check(ctx, chrome, panels.CheckOptions{
		HTML: html, Sites: sites, Script: input.Script, Width: input.Width, Dark: input.Dark,
		Scope: browser.Scope{
			ConversationID: ToolContextFromContext(ctx).ConversationID + ":panel-check",
			CWD:            state.WorkingDirectory(),
		},
		Load: loadPanelItems,
	})
	if err != nil {
		return projectAnswer{}, err
	}
	return answerWith(report, screenshot)
}

// loadPanelItems reads a whole collection for a panel that is being tried.
func loadPanelItems(ctx context.Context, collection string) (json.RawMessage, error) {
	items := []json.RawMessage{}
	request := projects.GetRequest{Collection: collection, Limit: 200}
	for {
		reply, err := callProject(ctx, request)
		if err != nil {
			return nil, err
		}
		if reply.Error != "" {
			return nil, errors.New(reply.Error)
		}
		var page struct {
			Items []json.RawMessage `json:"items"`
			Next  string            `json:"next"`
		}
		if err := json.Unmarshal(reply.Result, &page); err != nil {
			return nil, errors.Wrap(err, "invalid answer from the daemon")
		}
		items = append(items, page.Items...)
		if page.Next == "" {
			return json.Marshal(items)
		}
		request.Cursor = page.Next
	}
}

func callProject(ctx context.Context, request any) (tooltypes.ProjectReply, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return tooltypes.ProjectReply{}, errors.Wrap(err, "failed to encode the request")
	}
	return tooltypes.CallProject(ctx, payload)
}

func answerWith(output any, image []byte) (projectAnswer, error) {
	payload, err := json.Marshal(output)
	return projectAnswer{
		reply: tooltypes.ProjectReply{Result: payload},
		image: base64.StdEncoding.EncodeToString(image),
	}, errors.Wrap(err, "failed to encode the answer")
}
