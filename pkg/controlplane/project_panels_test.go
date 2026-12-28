package controlplane

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *projectFixture) document(t *testing.T, address string) *http.Response {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.url+address, nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer web-secret")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func TestProjectPanelAPI(t *testing.T) {
	f := newProjectFixture(t)
	project := "/api/projects/" + f.create(t, projects.Settings{Name: "Webshop"}).ID
	var panel shownPanel
	f.call(t, http.MethodPut, project+"/panels/board?title=Board&site=unpkg.com", "<p>First</p>", &panel)
	path := "/api/project-panels/" + panel.ID

	response := f.document(t, panel.Document)
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.NotContains(t, response.Header.Get("Content-Security-Policy"), "unpkg.com", "a site needs approval first")
	var approved shownPanel
	f.call(t, http.MethodPut, path+"/sites", `{"sites":["unpkg.com"]}`, &approved)
	assert.Equal(t, http.StatusNotFound, f.document(t, panel.Document).StatusCode, "an old address must not serve under the new policy")
	assert.Contains(t, f.document(t, approved.Document).Header.Get("Content-Security-Policy"), "connect-src https://unpkg.com;")

	var saved shownPanel
	status, body := f.request(t, http.MethodPut, project+"/panels/board?title=Board", "<p>Again</p>")
	assert.Equal(t, http.StatusConflict, status, body)
	f.call(t, http.MethodPatch, path, `{"title":"Tasks","icon":"board"}`, &saved)
	assert.Equal(t, "Tasks", saved.Title)
	f.call(t, http.MethodPost, path+"/restore", `{"version":1}`, &saved)
	assert.EqualValues(t, 2, saved.Version)
	var list struct{ Panels []shownPanel }
	f.call(t, http.MethodGet, project+"/panels", "", &list)
	assert.Equal(t, saved.Document, list.Panels[0].Document)
	var versions struct{ Versions []projects.PanelVersion }
	f.call(t, http.MethodGet, path+"/versions", "", &versions)
	assert.Equal(t, "Restored version 1", versions.Versions[0].Note)

	// A panel reads and changes its own project's items, and nothing else.
	f.call(t, http.MethodPost, project+"/data/apply", `{"collection":"tasks","definition":{"description":"Work."},"items":[{"id":"pay","data":{"title":"Pay"}}]}`, nil)
	var applied projects.ApplyResult
	f.call(t, http.MethodPost, path+"/items/apply", `{"collection":"tasks","items":[{"id":"new","data":{}}]}`, &applied)
	f.call(t, http.MethodPost, path+"/items/delete", fmt.Sprintf(`{"collection":"tasks","items":[{"id":"new","version":%d}]}`, applied.Items[0].Version), nil)
	var items projects.GetResult
	f.call(t, http.MethodGet, path+"/items?collection=tasks", "", &items)
	require.Len(t, items.Items, 1)
	status, body = f.request(t, http.MethodPost, path+"/items/apply", `{"collection":"mine","definition":{"description":"Mine."}}`)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, body, "cannot change what a collection means")

	f.call(t, http.MethodDelete, path, "", nil)
	assert.Equal(t, http.StatusNotFound, f.document(t, saved.Document).StatusCode)
	f.call(t, http.MethodGet, project+"/data/tasks", "", &items)
	assert.Len(t, items.Items, 1, "deleting a panel keeps the data")
}

func TestProjectSidebarAPI(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "storage.db")
	store := projects.NewStore(dbtest.Open(t, path))
	server := &Server{projects: store}
	template := panels.Template{
		ID: "work/board", Name: "board", Title: "Board", HTML: "<p>Board</p>",
		Collections: []panels.Collection{{Name: "tasks", Description: "Work.", Schema: map[string]any{"type": "object"}}},
		Sidebar:     &panels.Sidebar{Title: "Open", Collection: "tasks", Label: "title", Where: map[string]any{"done": false}},
	}
	assert.Equal(t, template.Sidebar, tools.DescribeTemplates([]panels.Template{template})[0].Sidebar)
	publish := func(projectID string, version int64) {
		t.Helper()
		request := projects.PanelApplyRequest{Name: "plan", Version: version}
		require.NoError(t, tools.FillFromTemplate(&request, []panels.Template{template}, template.ID))
		input, err := json.Marshal(request)
		require.NoError(t, err)
		_, err = server.callProjectTool(ctx, runnerregistry.ActiveTool{
			Name: tools.PanelApplyToolName, ConversationID: "chat",
			Project: &protocol.ProjectGrant{ID: projectID, Panels: true},
		}, input)
		require.NoError(t, err)
	}
	create := func(name string) string {
		t.Helper()
		project, err := store.Create(ctx, projects.CreateRequest{Settings: projects.Settings{Name: name}})
		require.NoError(t, err)
		publish(project.ID, 0)
		_, err = store.Apply(ctx, project.ID, "user", projects.ApplyRequest{
			Collection: "tasks", Items: []projects.ItemChange{
				{ID: "one", Data: map[string]any{"title": name, "done": false, "private": "not a label"}},
				{ID: "two", Data: map[string]any{"title": "Complete", "done": true}},
			},
		})
		require.NoError(t, err)
		return project.ID
	}
	create("Other project")
	id := create("Pay bill")
	panel, err := store.FindPanel(ctx, id, "plan")
	require.NoError(t, err)

	// A new daemon has only the saved database, no runner or extension.
	offline := &Server{projects: projects.NewStore(dbtest.Open(t, path))}
	router := mux.NewRouter()
	offline.setupProjectPanelRoutes(router.PathPrefix("/api").Subrouter())
	get := func(ctx context.Context, projectID string, status int) string {
		t.Helper()
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/projects/"+projectID+"/sidebar", nil)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		require.Equal(t, status, response.Code, response.Body.String())
		return response.Body.String()
	}
	get(ctx, id, http.StatusUnauthorized)
	user := contextWithPrincipal(ctx, Principal{ID: "user", Roles: []string{string(RoleUser)}})
	get(user, "missing", http.StatusNotFound)
	want := fmt.Sprintf(`{"sections":[{
		"panelId":%q, "panelName":"plan", "title":"Open", "collection":"tasks",
		"rows":[{"id":"one", "label":"Pay bill"}]
	}]}`, panel.ID)
	assert.JSONEq(t, want, get(user, id, http.StatusOK))
	template.Sidebar = nil
	publish(id, panel.Version)
	assert.JSONEq(t, `{"sections":[]}`, get(user, id, http.StatusOK))
}

func TestPanelErrorsAreGroupedForTheCurrentVersion(t *testing.T) {
	var reported panelErrors
	panel := projects.Panel{ID: "board", Version: 3}
	reported.add(panel, "draw is not defined")
	reported.add(panel, " draw is not defined ")
	reported.add(panel, "")
	require.Len(t, reported.list(panel), 1)
	assert.Equal(t, 2, reported.list(panel)[0].Count)
	for i := range 25 {
		reported.add(panel, fmt.Sprintf("error %d", i))
	}
	assert.Len(t, reported.list(panel), 20)
	panel.Version++
	assert.Empty(t, reported.list(panel))
}

func TestPanelToolsInARun(t *testing.T) {
	f := newAgentFixture(t, nil)
	folder := f.server.config.EmbeddedRunner.Workspace
	require.NoError(t, os.WriteFile(filepath.Join(folder, "board.html"), []byte("<p>First</p>"), 0o600))
	answers := f.run(chat.ChatRequest{ConversationID: "chat", ProjectID: f.project},
		calls("panel_get", `{}`),
		calls("panel_check", `{"path":"board.html","sites":["unpkg.com"]}`),
		calls("panel_apply", `{"name":"board","path":"board.html","title":"Board","icon":"board","sites":["unpkg.com"]}`),
		calls("panel_apply", `{"name":"board","path":"board.html"}`),
		func(string) (string, string) {
			assert.NoError(t, os.WriteFile(filepath.Join(folder, "board.html"), []byte("<p>Second</p>"), 0o600))
			return "panel_apply", `{"name":"board","path":"board.html","version":1,"note":"Say more"}`
		},
		func(string) (string, string) {
			panel, err := f.server.projects.FindPanel(t.Context(), f.project, "board")
			assert.NoError(t, err)
			f.server.panelErrors.add(panel, "draw is not defined")
			return "panel_get", `{"name":"board","version":1,"path":"copy.html"}`
		},
		calls("panel_get", `{"name":"board","path":"copy.html"}`),
		calls("panel_apply", `{"name":"other","path":"missing.html","title":"Other"}`),
		calls("panel_get", `{"name":"other"}`),
	)
	for _, prefix := range f.prefixes {
		assert.Contains(t, prefix, tools.ProjectInstructions+tools.PanelInstructions)
		assert.Equal(t, f.prefixes[0], prefix, "panels must not change what precedes the conversation")
	}
	assert.Contains(t, answers[0], "kodelet.items.watch")
	assert.Contains(t, answers[1], "This runner has no Chrome")
	assert.Contains(t, answers[2], `{"version":1,"url":"/projects/`+f.project+`/panels/board","needs_approval":["unpkg.com"]}`)
	assert.Contains(t, answers[3], "already exists")
	assert.Contains(t, answers[4], `"version":2`)
	assert.Contains(t, answers[5], "draw is not defined")
	copied, err := os.ReadFile(filepath.Join(folder, "copy.html"))
	require.NoError(t, err)
	assert.Equal(t, "<p>First</p>", string(copied))
	assert.Contains(t, answers[6], "failed to create the file", "an existing file is never overwritten")
	assert.Contains(t, answers[7], "failed to open the panel")
	assert.Contains(t, answers[8], `there is no panel "other"`)

	// A subagent shares the data but does not make panels, now or later.
	for _, request := range []chat.ChatRequest{{ConversationID: "child", ParentConversationID: "chat"}, {ConversationID: "child"}} {
		f.run(request)
		assert.Contains(t, f.tools, tools.ProjectDataApplyToolName)
		assert.NotContains(t, strings.Join(f.tools, " "), "panel_")
		assert.Contains(t, f.prefixes[0], tools.ProjectInstructions)
		assert.NotContains(t, f.prefixes[0], tools.PanelInstructions)
	}
}

// TestPanelExtensionProcess is a real extension that offers a panel.
func TestPanelExtensionProcess(_ *testing.T) {
	if os.Getenv("KODELET_PANEL_EXTENSION") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		request, err := readNativeReleaseMessage(reader)
		if err != nil {
			os.Exit(0)
		}
		if len(request.ID) == 0 {
			continue
		}
		var result any = extensions.EventResult{}
		if request.Method == "extension.initialize" {
			result = extensions.InitializeResult{Name: "work", PanelTemplates: []panels.Template{{
				Name: "board", Title: "Task board", Description: "Tasks by status.", Icon: "board", Sites: []string{"unpkg.com"}, HTML: "<p>Ready</p>",
				Collections: []panels.Collection{
					{Name: "tasks", Description: "Work to do.", Schema: map[string]any{"type": "object", "required": []string{"title"}}},
					{Name: "notes", Description: "The extension's notes.", Schema: map[string]any{"type": "object"}},
				},
			}}}
		}
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(data), data)
	}
}

// newPanelExtensionFixture has the extension in its runner's folder.
func newPanelExtensionFixture(t *testing.T) agentFixture {
	t.Helper()
	f := newAgentFixture(t, map[string]any{"extensions": map[string]any{"enabled": true, "discover_path": false}})
	directory := filepath.Join(f.server.config.EmbeddedRunner.Workspace, ".kodelet", "extensions")
	require.NoError(t, os.MkdirAll(directory, 0o700))
	executable, err := os.Executable()
	require.NoError(t, err)
	script := fmt.Sprintf("#!/bin/sh\nKODELET_PANEL_EXTENSION=1 exec %q -test.run '^TestPanelExtensionProcess$'\n", executable)
	require.NoError(t, os.WriteFile(filepath.Join(directory, "kodelet-extension-work"), []byte(script), 0o700))
	return f
}

func TestPanelTemplateInARun(t *testing.T) {
	f := newPanelExtensionFixture(t)
	watcher, stop := f.server.projectWatchers.watch(f.project)
	defer stop()

	answers := f.run(chat.ChatRequest{ConversationID: "chat", ProjectID: f.project},
		calls("project_data_apply", `{"collection":"notes","definition":{"description":"Our notes."}}`),
		calls("panel_get", `{}`),
		calls("panel_apply", `{"name":"tasks","template":"work/board","path":"board.html"}`),
		calls("panel_apply", `{"name":"tasks","template":"work/other"}`),
		calls("panel_apply", `{"name":"tasks","template":"work/board"}`),
		calls("project_data_describe", `{}`),
		calls("project_data_apply", `{"collection":"tasks","items":[{"data":{"done":true}}]}`),
		calls("panel_get", `{"name":"tasks","path":"copy.html"}`),
		func(string) (string, string) {
			// A user renames the panel before a newer version is published.
			panel, err := f.server.projects.FindPanel(t.Context(), f.project, "tasks")
			assert.NoError(t, err)
			_, err = f.server.projects.UpdatePanel(t.Context(), panel.ID, projects.PanelSettings{Title: new("Our board")})
			assert.NoError(t, err)
			return "panel_apply", `{"name":"tasks","template":"work/board","version":1}`
		},
	)
	assert.Contains(t, answers[1], `"templates":[{"id":"work/board","title":"Task board","description":"Tasks by status.","icon":"board","sites":["unpkg.com"],"collections":["tasks","notes"]}]`)
	assert.NotContains(t, answers[1], "<p>Ready</p>", "listing a panel must not fill the context with its page")
	assert.NotContains(t, f.prefixes[0], "work/board", "what an extension offers must not change the tool definitions")
	assert.Contains(t, answers[2], "either path or template")
	assert.Contains(t, answers[3], `there is no template "work/other"`)
	assert.Contains(t, answers[4], `"needs_approval":["unpkg.com"],"new_collections":["tasks"]`)
	assert.Contains(t, answers[5], "Our notes.")
	assert.Contains(t, answers[6], "missing property 'title'")
	notice, _ := f.server.projectWatchers.take(watcher)
	assert.Equal(t, projectNotice{Collections: []string{"notes", "tasks"}, Panels: true}, notice, "open pages must hear about a new collection")
	copied, err := os.ReadFile(filepath.Join(f.server.config.EmbeddedRunner.Workspace, "copy.html"))
	require.NoError(t, err)
	assert.Equal(t, "<p>Ready</p>", string(copied))
	panel, err := f.server.projects.FindPanel(t.Context(), f.project, "tasks")
	require.NoError(t, err)
	assert.Equal(t, []any{"Our board", "board", int64(2)}, []any{panel.Title, panel.Icon, panel.Version})
	versions, err := f.server.projects.PanelVersions(t.Context(), panel.ID)
	require.NoError(t, err)
	assert.Equal(t, "From the template work/board", versions[1].Note)
}

func TestAddPanelFromTemplate(t *testing.T) {
	f := newPanelExtensionFixture(t)
	f.run(chat.ChatRequest{ConversationID: "chat", ProjectID: f.project})
	web := projectFixture{conversationMoveFixture: &conversationMoveFixture{url: f.url}}
	templates := "/api/projects/" + f.project + "/panel-templates"
	watcher, stop := f.server.projectWatchers.watch(f.project)
	defer stop()

	status, list := web.request(t, http.MethodGet, templates, "")
	assert.Equal(t, http.StatusOK, status, list)
	assert.JSONEq(t, `{"templates":[{"id":"work/board","title":"Task board","description":"Tasks by status.","icon":"board","sites":["unpkg.com"],"collections":["tasks","notes"],"added":false}]}`, list)
	status, body := web.request(t, http.MethodPost, templates, `{"id":"work/other"}`)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, body, `"error":"there is no template \"work/other\""`)

	var added shownPanel
	web.call(t, http.MethodPost, templates+"?conversationId=chat", `{"id":"work/board"}`, &added)
	assert.Equal(t, []any{"board", "Task board", "board", "user"}, []any{added.Name, added.Title, added.Icon, added.CreatedBy})
	assert.Equal(t, []string{"unpkg.com"}, added.UnapprovedSites(), "a site still needs approval")
	assert.Equal(t, http.StatusOK, web.document(t, added.Document).StatusCode)
	notice, _ := f.server.projectWatchers.take(watcher)
	assert.Equal(t, projectNotice{Collections: []string{"tasks", "notes"}, Panels: true}, notice)

	_, list = web.request(t, http.MethodGet, templates+"?conversationId=chat", "")
	assert.Contains(t, list, `"added":true`)
	status, body = web.request(t, http.MethodPost, templates, `{"id":"work/board"}`)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, body, "already has the panel board")
}

func TestPanelTemplatesAskTheSelectedRunner(t *testing.T) {
	f := newProjectFixture(t)
	mac, macLink := f.register(t, "mac", "ready")
	linux, linuxLink := f.register(t, "linux", "ready")
	offline, _ := f.register(t, "server", "offline")
	var asked []string
	answer := func(name string) func(context.Context, string, any, any) error {
		return func(_ context.Context, _ string, params, result any) error {
			switch request := params.(type) {
			case protocol.WorkspaceCWDHintsParams:
				result.(*protocol.WorkspaceCWDHintsResult).BaseDir = request.CWD
			case runnerpayload.WorkspacePanelTemplatesParams:
				asked = append(asked, strings.Join([]string{name, request.CWD, request.EnvironmentProfile}, " "))
			}
			return nil
		}
	}
	macLink.call, linuxLink.call = answer("mac"), answer("linux")
	templates := func(runner string) string {
		return "/api/projects/" + f.create(t, projects.Settings{Name: "Webshop", RunnerID: runner, CWD: "/webshop", EnvironmentProfile: "node"}).ID + "/panel-templates"
	}
	path := templates(mac.RunnerID)
	f.call(t, http.MethodGet, path, "", nil)
	f.call(t, http.MethodGet, path+"?runnerId="+linux.RunnerID+"&cwd=/other&environmentProfile=", "", nil)
	assert.Equal(t, []string{"mac /webshop node", "linux /other "}, asked)

	_, body := f.request(t, http.MethodGet, templates(offline.RunnerID), "")
	assert.Contains(t, body, `"error":"runner is offline"`)
	macLink.call = func(context.Context, string, any, any) error {
		return &protocol.RPCError{Code: protocol.ErrorCodeMethodNotFound, Message: "method not found"}
	}
	_, body = f.request(t, http.MethodGet, path, "")
	assert.Contains(t, body, "this runner is too old for panel templates")
}

func TestPanelIconsMatchTheTool(t *testing.T) {
	for _, tool := range tools.ProjectTools(protocol.ProjectGrant{Panels: true}, nil, nil) {
		if tool.Name() != tools.PanelApplyToolName {
			continue
		}
		payload, err := json.Marshal(tool.GenerateSchema())
		require.NoError(t, err)
		var schema struct {
			Properties struct {
				Icon struct{ Enum []string }
			}
		}
		require.NoError(t, json.Unmarshal(payload, &schema))
		assert.Equal(t, panels.Icons, schema.Properties.Icon.Enum)
		return
	}
	t.Fatal("panel_apply is missing")
}

func TestPanelToolsNeedAGrantForPanels(t *testing.T) {
	f := newProjectFixture(t)
	project := f.create(t, projects.Settings{Name: "Webshop"})
	for _, name := range []string{tools.PanelGetToolName, tools.PanelApplyToolName, tools.PanelCheckToolName} {
		// The daemon refuses a subagent even if its runner offers the tool.
		_, err := f.server.callProjectTool(t.Context(), runnerregistry.ActiveTool{
			Name: name, ConversationID: "child", Project: &protocol.ProjectGrant{ID: project.ID},
		}, json.RawMessage(`{}`))
		assert.ErrorContains(t, err, "not available to this conversation")
	}
}
