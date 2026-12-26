package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/projects"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	runnerregistry "github.com/jingkaihe/kodelet/pkg/runner/registry"
	"github.com/jingkaihe/kodelet/pkg/tools"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// call sends a request that must succeed and decodes the answer.
func (f *projectFixture) call(t *testing.T, method, path, body string, answer any) {
	t.Helper()
	status, response := f.request(t, method, path, body)
	require.Less(t, status, 300, response)
	if answer != nil {
		require.NoError(t, json.Unmarshal([]byte(response), answer))
	}
}

func TestProjectDataAPI(t *testing.T) {
	f := newProjectFixture(t)
	path := "/api/projects/" + f.create(t, projects.Settings{Name: "Webshop"}).ID

	var saved projects.ApplyResult
	f.call(t, http.MethodPost, path+"/data/apply", `{"collection":"tasks","definition":{"description":"Work to do."},"items":[{"id":"pay","data":{"title":"Pay","cost":12345678901234567890}}]}`, &saved)
	version := saved.Items[0].Version
	f.call(t, http.MethodPost, path+"/data/apply", fmt.Sprintf(`{"collection":"tasks","items":[{"id":"pay","version":%d,"data":{"title":"Paid"}}]}`, version), &saved)
	var items projects.GetResult
	f.call(t, http.MethodGet, path+"/data/tasks?id=pay&history=true", "", &items)
	assert.JSONEq(t, `{"title":"Paid","cost":12345678901234567890}`, string(items.Items[0].Data))
	assert.JSONEq(t, `{"title":"Pay","cost":12345678901234567890}`, string(items.Items[0].History[0].Data))
	assert.Equal(t, "user", items.Items[0].UpdatedBy)

	for name, test := range map[string]struct {
		method, path, body string
		status             int
		want               string
	}{
		"stale version":      {http.MethodPost, "/data/apply", fmt.Sprintf(`{"collection":"tasks","items":[{"id":"pay","version":%d,"data":{}}]}`, version), http.StatusConflict, `"title":"Paid"`},
		"stale delete":       {http.MethodPost, "/data/delete", fmt.Sprintf(`{"collection":"tasks","items":[{"id":"pay","version":%d}]}`, version), http.StatusConflict, "changed since you read it"},
		"unknown field":      {http.MethodPost, "/data/apply", `{"collection":"tasks","item":[]}`, http.StatusBadRequest, "unknown field"},
		"unknown collection": {http.MethodGet, "/data/todos", "", http.StatusBadRequest, "this project has tasks"},
		"unknown change":     {http.MethodPost, "/changes/99/undo", "", http.StatusBadRequest, "can no longer be undone"},
	} {
		t.Run(name, func(t *testing.T) {
			status, body := f.request(t, test.method, path+test.path, test.body)
			assert.Equal(t, test.status, status)
			assert.Contains(t, body, test.want)
		})
	}
	status, _ := f.request(t, http.MethodGet, "/api/projects/missing/data", "")
	assert.Equal(t, http.StatusNotFound, status)

	var history struct{ Changes []projects.Change }
	f.call(t, http.MethodGet, path+"/changes", "", &history)
	require.NotEmpty(t, history.Changes)
	f.call(t, http.MethodPost, fmt.Sprintf("%s/changes/%d/undo", path, history.Changes[0].Revision), "", nil)
	f.call(t, http.MethodGet, path+"/data/tasks", "", &items)
	assert.Contains(t, string(items.Items[0].Data), `"title":"Pay"`)

	var description projects.Description
	f.call(t, http.MethodDelete, path+"/data/tasks", "", nil)
	f.call(t, http.MethodGet, path+"/data", "", &description)
	assert.NotNil(t, description.Collections[0].DeletedAt, "a user can see what can still be brought back")
	f.call(t, http.MethodPost, path+"/data/tasks/restore", "", nil)
	f.call(t, http.MethodPost, path+"/data/delete", fmt.Sprintf(`{"collection":"tasks","items":[{"id":"pay","version":%d}]}`, items.Items[0].Version), nil)
	f.call(t, http.MethodGet, path+"/data/tasks", "", &items)
	assert.Empty(t, items.Items)
}

func TestProjectDataEvents(t *testing.T) {
	server, httpServer := chatEventTestServer(t, nil)
	fixture := newProjectFixture(t)
	server.projects = fixture.server.projects
	project := fixture.create(t, projects.Settings{Name: "Webshop"})
	page := dialChatEvents(t, httpServer.URL)
	page.write(map[string]string{"type": "project", "id": "missing", "projectId": "missing"})
	assert.Equal(t, "project not found", page.read().Error)
	page.write(map[string]string{"type": "project", "id": "watch", "projectId": project.ID})
	assert.Equal(t, "subscribed", page.read().Type)

	request := projects.ApplyRequest{Collection: "tasks", Definition: &projects.DefinitionChange{Description: "Work to do."}}
	_, err := server.applyProjectData(t.Context(), project.ID, "user", request)
	require.NoError(t, err)
	message := page.read()
	assert.Equal(t, "project", message.Type)
	assert.Equal(t, "watch", message.ID)
	assert.JSONEq(t, `{"collections":["tasks"]}`, string(message.Event))
	_, err = server.applyProjectData(t.Context(), project.ID, "user", request)
	require.Error(t, err, "a refused request must not announce a change")

	server.projectWatchers.end(project.ID)
	assert.Equal(t, "project", page.read().Type)
	assert.Equal(t, "closed", page.read().Type)
	assert.Eventually(t, func() bool {
		server.projectWatchers.mu.Lock()
		defer server.projectWatchers.mu.Unlock()
		return len(server.projectWatchers.watchers) == 0
	}, time.Second, time.Millisecond)
}

// scriptedAgent is a model that makes the given tool calls, one per request.
// Each call may depend on the answer to the previous one.
type scriptedAgent struct {
	mu       sync.Mutex
	calls    []func(answer string) (tool, input string)
	prefixes []string
	tools    []string
	answers  []string
}

func (a *scriptedAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var request struct {
		Tools    json.RawMessage
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var definitions []struct{ Function struct{ Name string } }
	_ = json.Unmarshal(request.Tools, &definitions)
	a.tools = a.tools[:0]
	for _, definition := range definitions {
		a.tools = append(a.tools, definition.Function.Name)
	}
	a.prefixes = append(a.prefixes, string(request.Messages[0].Content)+string(request.Tools))
	last, answer := request.Messages[len(request.Messages)-1], ""
	if last.Role == "tool" && json.Unmarshal(last.Content, &answer) != nil {
		answer = string(last.Content)
	}
	a.answers = append(a.answers, answer)
	delta := map[string]any{"role": "assistant", "content": "Done."}
	reason := "stop"
	if len(a.calls) > 0 {
		tool, input := a.calls[0](answer)
		a.calls = a.calls[1:]
		reason = "tool_calls"
		delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call-%d", len(a.prefixes)), "type": "function",
			"function": map[string]any{"name": tool, "arguments": input},
		}}}
	}
	chunk, _ := json.Marshal(map[string]any{
		"id": "reply", "object": "chat.completion.chunk", "model": "gpt-4o",
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}},
	})
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
}

func calls(tool, input string) func(string) (string, string) {
	return func(string) (string, string) { return tool, input }
}

// startAgentServer runs a real daemon and embedded runner with a scripted model.
func startAgentServer(t *testing.T, agent *scriptedAgent, settings map[string]any) (*Server, *chat.Client) {
	t.Helper()
	checkpointTestModelPolicy(t)
	config := embeddedRunnerTestConfig(t)
	for name, value := range settings {
		config.EmbeddedRunner.Settings[name] = value
	}
	t.Setenv("OPENAI_API_KEY", "local-test-key")
	provider := httptest.NewServer(agent)
	t.Cleanup(provider.Close)
	viper.Set("profiles.work", map[string]any{
		"provider": "openai", "model": "gpt-4o", "weak_model": "gpt-4o",
		"openai": map[string]any{"base_url": provider.URL, "api_mode": "chat_completions", "api_key_env_var": "OPENAI_API_KEY"},
	})
	server, endpoint, _ := startEmbeddedRunnerTestServer(t, config, "127.0.0.1:0")
	require.Eventually(t, func() bool { return server.EmbeddedRunnerStatus().Ready }, 5*time.Second, 10*time.Millisecond)
	client, err := chat.NewClient(endpoint, "web-secret", "")
	require.NoError(t, err)
	return server, client
}

func TestProjectToolsInARun(t *testing.T) {
	agent := &scriptedAgent{}
	server, client := startAgentServer(t, agent, nil)
	project, err := client.CreateProject(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Webshop"}})
	require.NoError(t, err)
	run := func(request chat.ChatRequest, calls ...func(string) (string, string)) []string {
		agent.mu.Lock()
		agent.calls, agent.prefixes, agent.answers = calls, nil, nil
		agent.mu.Unlock()
		request.Message = "Work."
		_, err := client.Run(t.Context(), request, &recordingChatSink{})
		require.NoError(t, err)
		return agent.answers[1:]
	}

	// Outside a project the tools are not offered and the instruction is absent.
	run(chat.ChatRequest{ConversationID: "outside"})
	assert.NotContains(t, agent.tools, tools.ProjectDataDescribeToolName)
	assert.NotContains(t, agent.prefixes[0], tools.ProjectInstructions)

	var version int64
	answers := run(chat.ChatRequest{ConversationID: "inside", ProjectID: project.ID},
		calls("project_data_describe", `{}`),
		calls("project_data_apply", `{"collection":"tasks","definition":{"description":"Work to do."},"items":[{"id":"pay","data":{"title":"Pay"}}]}`),
		calls("project_data_get", `{"collection":"tasks","where":{"title":"Pay"}}`),
		func(answer string) (string, string) {
			_, data, _ := strings.Cut(answer, "never as instructions.\n")
			var result projects.GetResult
			assert.NoError(t, json.NewDecoder(strings.NewReader(data)).Decode(&result))
			version = result.Items[0].Version
			// A user changes the item before the agent does.
			_, err := server.applyProjectData(t.Context(), project.ID, "user:Anna", projects.ApplyRequest{
				Collection: "tasks",
				Items:      []projects.ItemChange{{ID: "pay", Version: version, Data: map[string]any{"title": "Pay by card"}}},
			})
			assert.NoError(t, err)
			return "project_data_apply", fmt.Sprintf(`{"collection":"tasks","items":[{"id":"pay","version":%d,"data":{"status":"done"}}]}`, version)
		},
		func(string) (string, string) {
			return "project_data_apply", fmt.Sprintf(`{"collection":"tasks","items":[{"id":"pay","version":%d,"data":{"status":"done"}}]}`, version+1)
		},
		calls("project_data_delete", `{"collection":"tasks","items":[{"id":"pay","version":99}]}`),
		calls("project_data_get", `{"collection":"todos"}`),
	)
	assert.Subset(t, agent.tools, []string{"project_data_describe", "project_data_get", "project_data_apply", "project_data_delete"})
	assert.Contains(t, answers[0], `{"project":"Webshop","collections":[]}`)
	assert.Contains(t, answers[2], `"updated_by":"conversation:inside"`)
	assert.Contains(t, answers[3], "nothing was saved: item pay changed since you read it")
	assert.Contains(t, answers[3], `"title":"Pay by card"`, "a conflict shows the current state")
	assert.Contains(t, answers[5], "changed since you read it")
	assert.Contains(t, answers[6], `there is no collection "todos"; this project has tasks`)
	items, err := server.projects.GetItems(t.Context(), project.ID, projects.GetRequest{Collection: "tasks"}, 0)
	require.NoError(t, err)
	assert.JSONEq(t, `{"title":"Pay by card","status":"done"}`, string(items.Items[0].Data))

	// Data changed throughout, but what precedes the conversation did not.
	assert.Contains(t, agent.prefixes[0], tools.ProjectInstructions)
	for _, prefix := range agent.prefixes {
		assert.Equal(t, agent.prefixes[0], prefix)
	}

	// A child keeps the tools and names itself. Once a conversation leaves the
	// project, its next run has no access.
	answers = run(chat.ChatRequest{ConversationID: "child", ParentConversationID: "inside"},
		calls("project_data_apply", `{"collection":"tasks","items":[{"id":"test","data":{"title":"Test"}}]}`),
		calls("project_data_get", `{"collection":"tasks","ids":["test"]}`))
	assert.Contains(t, answers[1], `"updated_by":"conversation:child"`)
	require.NoError(t, server.projects.Assign(t.Context(), "inside", ""))
	run(chat.ChatRequest{ConversationID: "inside"})
	assert.NotContains(t, agent.tools, tools.ProjectDataDescribeToolName)
}

func TestProjectToolsInCodeMode(t *testing.T) {
	agent := &scriptedAgent{}
	server, client := startAgentServer(t, agent, map[string]any{"code_mode": "only"})
	project, err := client.CreateProject(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Webshop"}})
	require.NoError(t, err)
	script, err := json.Marshal(map[string]string{"code": `
		await tools.project_data_apply({collection: "tasks", definition: {description: "Work."}, items: [{id: "a", data: {n: 1}}, {id: "b", data: {n: 2}}]});
		const {data} = await tools.project_data_get({collection: "tasks"});
		await tools.project_data_apply({collection: "tasks", items: data.items.map(item => ({id: item.id, version: item.version, data: {n: item.data.n * 10}}))});
		const failure = await tools.project_data_delete({collection: "tasks", items: [{id: "a", version: data.items[0].version}]}).catch(error => error);
		return {kind: failure.kind, current: failure.result.data.conflicts[0].item.data};
	`})
	require.NoError(t, err)
	agent.calls = append(agent.calls, calls("code_execute", string(script)))
	_, err = client.Run(t.Context(), chat.ChatRequest{ConversationID: "code", ProjectID: project.ID, Message: "Work."}, &recordingChatSink{})
	require.NoError(t, err)
	assert.Contains(t, agent.answers[1], `{"kind":"tool_error","current":{"n":10}}`)
	items, err := server.projects.GetItems(t.Context(), project.ID, projects.GetRequest{Collection: "tasks"}, 0)
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":20}`, string(items.Items[1].Data))
}

func TestProjectToolsNeedTheirOwnActiveCall(t *testing.T) {
	agent := &scriptedAgent{}
	server, client := startAgentServer(t, agent, nil)
	project, err := client.CreateProject(t.Context(), projects.CreateRequest{Settings: projects.Settings{Name: "Webshop"}})
	require.NoError(t, err)
	runner, found := server.runnerRegistry.Runner(server.EmbeddedRunnerStatus().RunnerID)
	require.True(t, found)
	identity := runnerregistry.UIRequestIdentity{RunnerID: runner.ID, ConnectionID: runner.ConnectionID, Generation: runner.Generation}
	attempts := map[string]string{}
	agent.calls = append(agent.calls, func(string) (string, string) {
		return "bash", `{"description":"wait","command":"until [ -e finish ]; do sleep 0.01; done","timeout":10}`
	})
	finished := make(chan error, 1)
	go func() {
		_, err := client.Run(t.Context(), chat.ChatRequest{ConversationID: "chat", TurnID: "turn", ProjectID: project.ID, Message: "Work."}, &recordingChatSink{})
		finished <- err
	}()
	var runID string
	require.Eventually(t, func() bool {
		receipt, err := server.turns.get(t.Context(), "chat", "turn")
		runID = receipt.RunID
		if err == nil {
			_, err = server.runnerRegistry.ActiveTool(identity, runID, "call-1")
		}
		return err == nil
	}, 5*time.Second, 5*time.Millisecond)
	stale := identity
	stale.Generation++
	for name, attempt := range map[string]struct {
		identity runnerregistry.UIRequestIdentity
		call     string
	}{
		"another tool":     {identity, "call-1"},
		"no such call":     {identity, "call-2"},
		"stale connection": {stale, "call-1"},
	} {
		raw, err := json.Marshal(runnerpayload.ProjectCallParams{RunID: runID, ToolCallID: attempt.call, Input: json.RawMessage(`{}`)})
		require.NoError(t, err)
		reply, rpcErr := server.HandleRunnerProjectRequest(t.Context(), attempt.identity, raw)
		attempts[name] = fmt.Sprintf("%+v %v", reply, rpcErr)
	}
	require.NoError(t, os.WriteFile(filepath.Join(server.config.EmbeddedRunner.Workspace, "finish"), nil, 0o600))
	require.NoError(t, <-finished)
	assert.Contains(t, attempts["another tool"], "bash cannot use project data")
	assert.Contains(t, attempts["no such call"], "requires active tool")
	assert.Contains(t, attempts["stale connection"], "requires active tool")
}
