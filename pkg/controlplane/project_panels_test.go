package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/projects"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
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
	agent := &scriptedAgent{}
	server, client := startAgentServer(t, agent, nil)
	project, err := client.CreateProject(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Webshop"}})
	require.NoError(t, err)
	folder := server.config.EmbeddedRunner.Workspace
	require.NoError(t, os.WriteFile(filepath.Join(folder, "board.html"), []byte("<p>First</p>"), 0o600))
	run := func(request chat.ChatRequest, calls ...func(string) (string, string)) []string {
		agent.mu.Lock()
		agent.calls, agent.answers = calls, nil
		agent.mu.Unlock()
		request.Message = "Work."
		_, err := client.Run(t.Context(), request, &recordingChatSink{})
		require.NoError(t, err)
		return agent.answers[1:]
	}
	answers := run(chat.ChatRequest{ConversationID: "chat", ProjectID: project.ID},
		calls("panel_get", `{}`),
		calls("panel_check", `{"path":"board.html","sites":["unpkg.com"]}`),
		calls("panel_apply", `{"name":"board","path":"board.html","title":"Board","icon":"board","sites":["unpkg.com"]}`),
		calls("panel_apply", `{"name":"board","path":"board.html"}`),
		func(string) (string, string) {
			assert.NoError(t, os.WriteFile(filepath.Join(folder, "board.html"), []byte("<p>Second</p>"), 0o600))
			return "panel_apply", `{"name":"board","path":"board.html","version":1,"note":"Say more"}`
		},
		func(string) (string, string) {
			panel, err := server.projects.FindPanel(t.Context(), project.ID, "board")
			assert.NoError(t, err)
			server.panelErrors.add(panel, "draw is not defined")
			return "panel_get", `{"name":"board","version":1,"path":"copy.html"}`
		},
		calls("panel_get", `{"name":"board","path":"copy.html"}`),
		calls("panel_apply", `{"name":"other","path":"missing.html","title":"Other"}`),
		calls("panel_get", `{"name":"other"}`),
	)
	assert.Contains(t, answers[0], "kodelet.items.watch")
	assert.Contains(t, answers[1], "This runner has no Chrome")
	assert.Contains(t, answers[2], `{"version":1,"url":"/projects/`+project.ID+`/panels/board","needs_approval":["unpkg.com"]}`)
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
		run(request)
		assert.Contains(t, agent.tools, tools.ProjectDataApplyToolName)
		assert.NotContains(t, strings.Join(agent.tools, " "), "panel_")
	}
}

func TestPanelIconsMatchTheTool(t *testing.T) {
	for _, tool := range tools.ProjectTools(protocol.ProjectGrant{Panels: true}, nil) {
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
		assert.Equal(t, projects.PanelIcons, schema.Properties.Icon.Enum)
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
