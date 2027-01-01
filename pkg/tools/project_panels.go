package tools

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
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

// PanelApplyInput publishes a panel from a file or an extension.
type PanelApplyInput struct {
	Name     string   `json:"name" jsonschema:"description=The panel's name in links: lowercase letters\\, numbers and dashes."`
	Path     string   `json:"path,omitempty" jsonschema:"description=The HTML file to publish\\, relative to the workspace or absolute."`
	Template string   `json:"template,omitempty" jsonschema:"description=Instead of path: the ID of a template that panel_get lists."`
	Version  int64    `json:"version,omitempty" jsonschema:"description=The current version you read. Omit it only for a new panel."`
	Title    *string  `json:"title,omitempty" jsonschema:"description=Shown to users. Required for a new panel\\, unless it comes from a template."`
	Icon     *string  `json:"icon,omitempty" jsonschema:"enum=board,enum=calendar,enum=chart,enum=checklist,enum=code,enum=database,enum=diagram,enum=document,enum=flask,enum=image,enum=list,enum=map,enum=note,enum=panel,enum=table,enum=timeline"`
	Sites    []string `json:"sites,omitempty" jsonschema:"description=Every HTTPS host that the panel loads from\\, such as cdn.jsdelivr.net. The user must approve new ones. Omit it to keep the current list; [] clears it."`
	Note     string   `json:"note,omitempty" jsonschema:"description=What changed\\, in one short sentence."`
}

// PanelCheckInput tries a file before it is published.
type PanelCheckInput struct {
	Path       string   `json:"path" jsonschema:"description=The HTML file to try\\, relative to the workspace or absolute."`
	Sites      []string `json:"sites,omitempty" jsonschema:"description=The HTTPS hosts that the panel loads from."`
	Script     string   `json:"script,omitempty" jsonschema:"description=JavaScript to run in the panel once it has loaded\\, for example to click a button. It can await\\, and what it returns is reported."`
	Width      int      `json:"width,omitempty" jsonschema:"description=The panel's width in pixels\\, 720 by default. Beside a chat it is often about 400."`
	Dark       bool     `json:"dark,omitempty" jsonschema:"description=Use the dark theme."`
	BesideChat bool     `json:"beside_chat,omitempty" jsonschema:"description=Include a sample chat beside the panel for visual comparison. Width still sets the panel width."`
}

// PanelGetOutput lists a project's panels, or describes one.
type PanelGetOutput struct {
	Panels    []projects.Panel      `json:"panels,omitempty"`
	Guide     string                `json:"guide,omitempty"`
	Templates []PanelTemplate       `json:"templates,omitempty"`
	Panel     *projects.Panel       `json:"panel,omitempty"`
	Errors    []projects.PanelError `json:"errors,omitempty"`
	Path      string                `json:"path,omitempty"`
}

// PanelTemplate describes a panel that an extension offers.
type PanelTemplate struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	Icon        string          `json:"icon,omitempty"`
	Sites       []string        `json:"sites,omitempty"`
	Collections []string        `json:"collections,omitempty"`
	Sidebar     *panels.Sidebar `json:"sidebar,omitempty"`
}

// PanelTools returns the tools that read, try and publish a project's panels.
// They run on the runner, because they need the workspace's files and Chrome.
func PanelTools(chrome panels.Browser, templates []panels.Template) []tooltypes.Tool {
	return []tooltypes.Tool{
		&projectTool[PanelGetInput, PanelGetOutput]{
			name:  PanelGetToolName,
			short: "List the project's panels with the guide for writing one, or read a panel into a file.",
			description: `Read the panels of this conversation's project. A panel is a web page saved to the project, such as a board, a timeline or a diagram, that shows and changes the project's shared data.

Without arguments this lists the panels, the templates that extensions offer, and the guide for writing one. Read the guide before you write or change a panel. With a name it describes one panel, with the errors that it reported to its users; add path to get its HTML as a file to edit.`,
			untrusted: true,
			run: func(ctx context.Context, state tooltypes.State, input PanelGetInput) (json.RawMessage, []byte, error) {
				return getPanel(ctx, state, templates, input)
			},
			summarize: func(input PanelGetInput, output PanelGetOutput) string {
				if input.Name == "" {
					return "Looked at " + count(len(output.Panels), "panel")
				}
				return "Read the panel " + input.Name
			},
		},
		&projectTool[PanelCheckInput, panels.CheckReport]{
			name:  PanelCheckToolName,
			short: "Try a panel's HTML file in a real browser and see a screenshot.",
			description: `Try a panel's HTML file in the runner's Chrome, in the same sandbox and with a copy of the project's data. Changes that the panel makes are reported but not saved.

Returns a screenshot, the errors, the addresses that the sandbox blocked, and the changes. Use script to try what a user would do. Check a panel, and look at the screenshot, before you publish it.`,
			run: func(ctx context.Context, state tooltypes.State, input PanelCheckInput) (json.RawMessage, []byte, error) {
				return checkPanel(ctx, state, chrome, input)
			},
			summarize: func(input PanelCheckInput, output panels.CheckReport) string {
				if problems := len(output.Errors) + len(output.Blocked); problems > 0 {
					return "Tried " + filepath.Base(input.Path) + " and found " + count(problems, "problem")
				}
				return "Tried " + filepath.Base(input.Path)
			},
		},
		&projectTool[PanelApplyInput, projects.PanelApplyResult]{
			name:  PanelApplyToolName,
			short: "Publish an HTML file or a template as a panel of the project.",
			description: `Publish an HTML file, or a template from an extension, as a panel of this conversation's project or as the next version of one. Make a panel only when the user asks for one.

A template brings its own title, icon and sites, and creates the collections it needs that the project does not have. The project gets its own copy, so to change it, read it into a file with panel_get and publish that.

Users can open it from the panel's icon beside any chat in the project, and can go back to an earlier version. If needs_approval lists sites, tell the user that the panel asks them to allow those when they open it.`,
			run: func(ctx context.Context, state tooltypes.State, input PanelApplyInput) (json.RawMessage, []byte, error) {
				return applyPanel(ctx, state, templates, input)
			},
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

func getPanel(ctx context.Context, state tooltypes.State, templates []panels.Template, input PanelGetInput) (json.RawMessage, []byte, error) {
	if input.Name == "" && (input.Path != "" || input.Version != 0) {
		return nil, nil, errors.New("name the panel to read")
	}
	path := ""
	if input.Path != "" {
		var err error
		if path, err = panelPath(state, input.Path); err != nil {
			return nil, nil, err
		}
	}
	found, err := askProject[projects.PanelGetResult](ctx, projects.PanelGetRequest{Name: input.Name, Version: input.Version, HTML: path != ""})
	if err != nil {
		return nil, nil, err
	}
	output := PanelGetOutput{Panels: found.Panels, Panel: found.Panel, Errors: found.Errors}
	if input.Name == "" {
		output.Guide = panelGuide
		output.Templates = DescribeTemplates(templates)
	}
	if path != "" {
		html, err := panels.Decompress(found.HTML)
		if err != nil {
			return nil, nil, err
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return nil, nil, errors.Wrap(err, "failed to create the file")
		}
		_, writeErr := file.Write(html)
		if closeErr := file.Close(); writeErr != nil || closeErr != nil {
			return nil, nil, errors.New("failed to write the panel's HTML")
		}
		output.Path = path
	}
	answer, err := json.Marshal(output)
	return answer, nil, err
}

func applyPanel(ctx context.Context, state tooltypes.State, templates []panels.Template, input PanelApplyInput) (json.RawMessage, []byte, error) {
	if (input.Path == "") == (input.Template == "") {
		return nil, nil, errors.New("give either path or template")
	}
	request := projects.PanelApplyRequest{
		Name: input.Name, Version: input.Version, Title: input.Title, Icon: input.Icon,
		Sites: input.Sites, Note: input.Note,
	}
	var err error
	if input.Template != "" {
		err = FillFromTemplate(&request, templates, input.Template)
	} else {
		_, request.HTML, err = readPanel(state, input.Path)
	}
	if err != nil {
		return nil, nil, err
	}
	answer, err := askProject[json.RawMessage](ctx, request)
	return answer, nil, err
}

// DescribeTemplates leaves out the pages and schemas.
func DescribeTemplates(templates []panels.Template) []PanelTemplate {
	described := make([]PanelTemplate, len(templates))
	for i, template := range templates {
		described[i] = PanelTemplate{
			ID: template.ID, Title: template.Title, Description: template.Description, Icon: template.Icon, Sites: template.Sites,
			Sidebar: template.Sidebar,
		}
		for _, collection := range template.Collections {
			described[i].Collections = append(described[i].Collections, collection.Name)
		}
	}
	return described
}

// FillFromTemplate completes a request to publish a panel. An update keeps the
// title and icon, which a user may have changed.
func FillFromTemplate(request *projects.PanelApplyRequest, templates []panels.Template, id string) error {
	index := slices.IndexFunc(templates, func(template panels.Template) bool { return template.ID == id })
	if index < 0 {
		return errors.Errorf("there is no template %q", id)
	}
	template := templates[index]
	if request.Version == 0 {
		request.Title = cmp.Or(request.Title, &template.Title)
		request.Icon = cmp.Or(request.Icon, &template.Icon)
	}
	if request.Sites == nil {
		request.Sites = append([]string{}, template.Sites...)
	}
	request.Note = cmp.Or(request.Note, "From the template "+id)
	request.Collections = template.Collections
	request.Sidebar = template.Sidebar
	request.ClearSidebar = request.Version != 0 && template.Sidebar == nil
	var err error
	request.HTML, err = panels.Compress([]byte(template.HTML))
	return err
}

func checkPanel(ctx context.Context, state tooltypes.State, chrome panels.Browser, input PanelCheckInput) (json.RawMessage, []byte, error) {
	html, _, err := readPanel(state, input.Path)
	if err != nil {
		return nil, nil, err
	}
	sites, err := panels.NormalizeSites(input.Sites)
	if err != nil {
		return nil, nil, err
	}
	if chrome == nil || !chrome.Enabled() {
		answer, err := json.Marshal(panels.CheckReport{
			Errors: []string{}, Blocked: []string{}, Changes: []json.RawMessage{},
			Note: "This runner has no Chrome, so only the file's size and sites were checked. Ask the user to look at the panel after you publish it.",
		})
		return answer, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	report, screenshot, err := panels.Check(ctx, chrome, panels.CheckOptions{
		HTML: html, Sites: sites, Script: input.Script, Width: input.Width, Dark: input.Dark,
		BesideChat: input.BesideChat,
		Scope: browser.Scope{
			ConversationID: ToolContextFromContext(ctx).ConversationID,
			CWD:            state.WorkingDirectory(),
		},
		Load: loadPanelItems,
	})
	if err != nil {
		return nil, nil, err
	}
	answer, err := json.Marshal(report)
	return answer, screenshot, err
}

// loadPanelItems reads a whole collection for a panel that is being tried.
func loadPanelItems(ctx context.Context, collection string) (json.RawMessage, error) {
	type itemsPage struct {
		Items []json.RawMessage `json:"items"`
		Next  string            `json:"next"`
	}
	items := []json.RawMessage{}
	request := projects.GetRequest{Collection: collection, Limit: 200}
	for {
		page, err := askProject[itemsPage](ctx, request)
		if err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		if page.Next == "" {
			return json.Marshal(items)
		}
		request.Cursor = page.Next
	}
}

// askProject sends the daemon a request that the runner made itself.
func askProject[Answer any](ctx context.Context, request any) (answer Answer, err error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return answer, errors.Wrap(err, "failed to encode the request")
	}
	reply, err := tooltypes.CallProject(ctx, payload)
	if err != nil {
		return answer, err
	}
	return answer, errors.Wrap(json.Unmarshal(reply, &answer), "invalid answer from the daemon")
}
