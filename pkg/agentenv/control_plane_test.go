package agentenv

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	_ Environment   = (*ControlPlaneEnvironment)(nil)
	_ OutcomeCloser = (*ControlPlaneEnvironment)(nil)
)

// centralTool is a control-plane tool that records its calls.
type centralTool struct {
	*remoteToolProxy
	events *[]string
	inputs []string
	result tooltypes.ToolResult
}

func newCentralTool(name string, events *[]string) *centralTool {
	return &centralTool{
		remoteToolProxy: newRemoteToolProxy(runnerpayload.ToolDefinition{
			Name: name, Description: "Look something up", Group: "memory", Short: "Look up.",
			InputSchema: map[string]any{"type": "object"}, OutputSchema: map[string]any{"type": "object"},
		}),
		events: events,
		result: tooltypes.BaseToolResult{Result: "from the daemon"},
	}
}

func (t *centralTool) ValidateInput(_ tooltypes.State, input string) error {
	if input == `{"invalid":true}` {
		return errors.New("query is required")
	}
	return nil
}

func (t *centralTool) Execute(_ context.Context, _ tooltypes.State, input string) tooltypes.ToolResult {
	*t.events = append(*t.events, "execute")
	t.inputs = append(t.inputs, input)
	return t.result
}

// centralController is a runner that records hooks and calls. A test can answer both.
type centralController struct {
	fakeRemoteController
	events   *[]string
	hook     func(runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error)
	answer   func(runnerpayload.ToolExecuteParams) (runnerpayload.ToolExecuteResult, error)
	executed []runnerpayload.ToolExecuteParams
}

func (c *centralController) CallRun(ctx context.Context, runID, method string, params any, result any) error {
	value, ok := params.(runnerpayload.LifecycleDispatchParams)
	if !ok || (value.Event != runnerpayload.LifecycleToolCall && value.Event != runnerpayload.LifecycleToolResult) {
		return c.fakeRemoteController.CallRun(ctx, runID, method, params, result)
	}
	*c.events = append(*c.events, string(value.Event))
	reply := runnerpayload.LifecycleDispatchResult{StructuredResult: value.StructuredResult, Accepted: true}
	if c.hook != nil {
		var err error
		if reply, err = c.hook(value); err != nil {
			return err
		}
	}
	return assignRemoteResult(result, reply)
}

func (c *centralController) ExecuteTool(_ context.Context, params runnerpayload.ToolExecuteParams, updates func(runnerpayload.ToolUpdateParams)) (runnerpayload.ToolExecuteResult, error) {
	c.executed = append(c.executed, params)
	structured := tooltypes.StructuredToolResult{ToolName: params.Name, Success: true}
	if updates != nil {
		updates(runnerpayload.ToolUpdateParams{Input: params.Input, Result: runnerpayload.ToolResult{Structured: structured}})
	}
	if c.answer != nil {
		return c.answer(params)
	}
	structured.Data = json.RawMessage(`{"id":9007199254740993}`)
	return runnerpayload.ToolExecuteResult{Result: runnerpayload.ToolResult{Structured: structured, DisplayOutput: "from the runner"}}, nil
}

func offer(tools ...tooltypes.Tool) func() []tooltypes.Tool {
	return func() []tooltypes.Tool { return tools }
}

type centralFixture struct {
	*ControlPlaneEnvironment
	controller *centralController
	tool       *centralTool
	events     *[]string
}

func centralManifest() runnerpayload.Manifest {
	return runnerpayload.Manifest{
		RunID: "run", WorkingDirectory: "/workspace",
		Capabilities: runnerpayload.EnvironmentCapabilities{EnvironmentReload: true, ScriptToolCalls: true, ToolUpdates: true},
		Config:       runnerpayload.EnvironmentConfig{CodeMode: "only"},
		Tools:        []runnerpayload.ToolDefinition{{Name: "bash"}, {Name: "code_execute"}, {Name: "skill", ModelOnly: true}, {Name: "view_image"}},
	}
}

// openCentral opens a run whose daemon adds the tool memory_lookup.
func openCentral(t *testing.T, manifest runnerpayload.Manifest, config llmtypes.Config, options ControlPlaneOptions) *centralFixture {
	t.Helper()
	events := &[]string{}
	fixture := &centralFixture{
		controller: &centralController{events: events, fakeRemoteController: fakeRemoteController{manifest: manifest}},
		tool:       newCentralTool("memory_lookup", events),
		events:     events,
	}
	if options.Extensions == nil {
		options.Extensions = offer(fixture.tool)
	}
	fixture.ControlPlaneEnvironment = NewControlPlaneEnvironment(NewRemoteEnvironment(fixture.controller, "runner"), options)
	_, err := fixture.Open(t.Context(), RunSpec{ConversationID: "conversation", Config: config})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fixture.Close(context.Background())) })
	return fixture
}

func (f *centralFixture) placement(name string) ToolPlacement {
	definition, _ := f.Manifest().ToolDefinition(name)
	return definition.Placement
}

func TestControlPlaneEnvironmentCombinesTools(t *testing.T) {
	fixture := openCentral(t, centralManifest(), llmtypes.Config{}, ControlPlaneOptions{})
	manifest := fixture.Manifest()
	assert.Equal(t, []string{ReloadResourcesToolName}, fixture.controller.openParams.ReservedToolNames, "another clash must not fail the run")
	assert.Equal(t, []string{"bash", "code_execute", "memory_lookup", ReloadResourcesToolName, "skill", "view_image"}, manifest.ToolNames())
	assert.Equal(t, ToolPlacementEnvironment, fixture.placement("bash"))
	for _, name := range []string{"code_execute", "memory_lookup", ReloadResourcesToolName} {
		assert.Equal(t, ToolPlacementControlPlane, fixture.placement(name), name)
	}
	definition, _ := manifest.ToolDefinition("memory_lookup")
	assert.Equal(t, "memory", definition.Group)
	assert.Equal(t, "Look up.", definition.Short)
	assert.Equal(t, map[string]any{"type": "object"}, definition.OutputSchema)
	reload, _ := manifest.ToolDefinition(ReloadResourcesToolName)
	assert.Equal(t, reloadResourcesDescription, reload.Description)
	assert.Equal(t, map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}, reload.InputSchema)
	assert.True(t, reload.ModelOnly)

	manifest.Tools[0].Name = "changed"
	assert.Equal(t, "bash", fixture.Manifest().Tools[0].Name, "callers must not change the pinned manifest")
	require.NoError(t, fixture.Close(t.Context()))
	assert.Empty(t, fixture.Manifest())
}

func TestControlPlaneEnvironmentTakesOverTools(t *testing.T) {
	manifest := centralManifest()
	builtin := newCentralTool("project_data_get", &[]string{})
	manifest.Tools = append(manifest.Tools, runnerpayload.ToolDefinition{Name: "memory_lookup", ExtensionID: "memory"})
	fixture := openCentral(t, manifest, llmtypes.Config{}, ControlPlaneOptions{
		Extensions: offer(newCentralTool("bash", &[]string{}), newCentralTool("project_data_get", &[]string{}), newCentralTool("memory_lookup", &[]string{})),
		Tools:      []tooltypes.Tool{builtin},
	})
	assert.Equal(t, ToolPlacementEnvironment, fixture.placement("memory_lookup"), "a runner may keep the extension to itself")
	assert.Equal(t, ToolPlacementEnvironment, fixture.placement("bash"), "an extension never replaces a built-in tool")
	definition, _ := fixture.Manifest().ToolDefinition("project_data_get")
	assert.Same(t, builtin, definition.Tool, "a built-in tool needs no offer from the runner, and wins over every extension")
}

func TestOlderRunnerOffersItsToolsDirectly(t *testing.T) {
	manifest := centralManifest()
	manifest.Capabilities = runnerpayload.EnvironmentCapabilities{CodeExecution: true}
	fixture := openCentral(t, manifest, llmtypes.Config{}, ControlPlaneOptions{})
	assert.True(t, fixture.controller.openParams.CodeExecution, "it refuses code_mode only without this")
	assert.Empty(t, fixture.Manifest().Config.CodeMode)
	assert.Equal(t, []string{"bash", "memory_lookup", "skill", "view_image"}, fixture.Manifest().ToolNames())
}

func TestControlPlaneEnvironmentRoutesByPlacement(t *testing.T) {
	var served []string
	fixture := openCentral(t, centralManifest(), llmtypes.Config{}, ControlPlaneOptions{
		Services: func(ctx context.Context, name string) context.Context {
			served = append(served, name)
			return ctx
		},
	})
	fixture.tool.result = structuredCentralResult{BaseToolResult: tooltypes.BaseToolResult{Result: "answer"}, data: "machine data"}
	execution, err := fixture.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", ToolCallID: "call"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "answer", execution.Result.GetResult())
	assert.True(t, execution.StructuredResult.Success)
	assert.Nil(t, execution.StructuredResult.Data, "machine data is only for scripts")
	assert.Equal(t, []string{"{}"}, fixture.tool.inputs)
	assert.Equal(t, []string{"tool.call", "execute", "tool.result"}, *fixture.events)
	assert.Equal(t, []string{"memory_lookup"}, served)
	assert.Empty(t, fixture.controller.executed)

	_, err = fixture.ExecuteTool(t.Context(), ToolRequest{Name: "bash", Input: "{}"}, nil)
	require.NoError(t, err)
	require.Len(t, fixture.controller.executed, 1)
	assert.Len(t, fixture.tool.inputs, 1)
}

func TestControlPlaneEnvironmentAppliesRestrictions(t *testing.T) {
	limited := &llmtypes.ExecutionOptions{AllowedTools: new([]string{"bash"})}
	for _, test := range []struct {
		name    string
		config  llmtypes.Config
		runner  *llmtypes.ExecutionOptions
		turn    []string
		outcome tooltypes.ToolOutcome
	}{
		{name: "request options", config: llmtypes.Config{ExecutionOptions: limited}, outcome: tooltypes.OutcomeBlocked},
		{name: "runner options", runner: limited},
		{name: "recipe", config: llmtypes.Config{AllowedTools: []string{"bash"}, RecipeToolRestriction: true}, outcome: tooltypes.OutcomeBlockedByRecipe},
		{name: "agent.init", turn: []string{"bash"}, outcome: tooltypes.OutcomeBlockedByExtension},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest := centralManifest()
			manifest.Config.Options = test.runner
			fixture := openCentral(t, manifest, test.config, ControlPlaneOptions{})
			if test.turn != nil {
				fixture.controller.lifecycleReply = runnerpayload.LifecycleDispatchResult{ToolsModified: true, AllowedTools: test.turn}
				_, err := fixture.ProcessAgentInit(t.Context(), "", fixture.Manifest().ToolNames())
				require.NoError(t, err)
			}
			assert.Equal(t, test.turn != nil, fixture.placement("memory_lookup") != "", "only a turn's restriction leaves it listed")
			execution, err := fixture.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
			require.NoError(t, err)
			assert.Empty(t, fixture.tool.inputs)
			assert.Empty(t, *fixture.events, "a denied call must not reach hooks")
			if test.outcome != "" {
				assert.Equal(t, test.outcome, execution.StructuredResult.Outcome)
				assert.Equal(t, "blocked", execution.FailureKind)
				assert.Equal(t, "not_started", execution.FailureOutcome)
			}
		})
	}
}

func TestControlPlaneEnvironmentAppliesHooks(t *testing.T) {
	request := ToolRequest{Name: "memory_lookup", Input: `{"query":"original"}`, ToolCallID: "call"}
	run := func(t *testing.T, hook func(runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error)) (*centralFixture, ToolExecution, error) {
		t.Helper()
		fixture := openCentral(t, centralManifest(), llmtypes.Config{}, ControlPlaneOptions{})
		fixture.controller.hook = hook
		execution, err := fixture.ExecuteTool(t.Context(), request, nil)
		return fixture, execution, err
	}
	t.Run("changed input", func(t *testing.T) {
		fixture, execution, err := run(t, func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
			assert.Equal(t, "call", params.ToolCallID)
			assert.False(t, params.Strict)
			if params.Event == runnerpayload.LifecycleToolResult {
				assert.JSONEq(t, `{"query":"changed"}`, string(params.ToolInput))
			}
			return runnerpayload.LifecycleDispatchResult{ToolInput: json.RawMessage(`{"query":"changed"}`), StructuredResult: params.StructuredResult}, nil
		})
		require.NoError(t, err)
		assert.Equal(t, []string{`{"query":"changed"}`}, fixture.tool.inputs)
		assert.JSONEq(t, `{"query":"changed"}`, execution.Input)
	})
	t.Run("blocked", func(t *testing.T) {
		fixture, execution, err := run(t, func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
			return runnerpayload.LifecycleDispatchResult{Blocked: true, Reason: "private", StructuredResult: params.StructuredResult}, nil
		})
		require.NoError(t, err)
		assert.Contains(t, execution.Result.AssistantFacing(), "private")
		assert.Equal(t, tooltypes.OutcomeBlockedByExtension, execution.StructuredResult.Outcome)
		assert.Equal(t, "not_started", execution.FailureOutcome)
		assert.Equal(t, []string{"tool.call", "tool.result"}, *fixture.events)
	})
	t.Run("redacted output", func(t *testing.T) {
		_, execution, err := run(t, func(runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
			return runnerpayload.LifecycleDispatchResult{
				StructuredResult: &tooltypes.StructuredToolResult{ToolName: "memory_lookup", Error: "withheld"}, Modified: true,
			}, nil
		})
		require.NoError(t, err)
		assert.True(t, execution.Modified, "callers must use the changed result")
		assert.Equal(t, "withheld", execution.StructuredResult.Error)
	})
	t.Run("lost connection", func(t *testing.T) {
		_, _, err := run(t, func(runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
			return runnerpayload.LifecycleDispatchResult{}, errors.New("connection lost")
		})
		require.ErrorContains(t, err, "connection lost")
	})
}

func TestControlPlaneEnvironmentReportsToolFailures(t *testing.T) {
	fixture := openCentral(t, centralManifest(), llmtypes.Config{}, ControlPlaneOptions{})
	_, err := fixture.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{"}, nil)
	require.ErrorContains(t, err, "not valid JSON")
	execution, err := fixture.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: `{"invalid":true}`}, nil)
	require.NoError(t, err)
	assert.Equal(t, "query is required", execution.StructuredResult.Error)
	assert.Equal(t, "invalid_input", execution.FailureKind)
	assert.Empty(t, fixture.tool.inputs)
	for _, result := range []tooltypes.ToolResult{nil, tooltypes.BaseToolResult{Error: "database is busy"}} {
		fixture.tool.result = result
		execution, err = fixture.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
		require.NoError(t, err)
		assert.True(t, execution.Result.IsError())
		assert.False(t, execution.StructuredResult.Success)
	}
	require.NoError(t, fixture.Close(t.Context()))
	_, err = fixture.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
	require.ErrorContains(t, err, "not open")
}

func TestControlPlaneEnvironmentCommandOpensCombinedTools(t *testing.T) {
	controller := &fakeRemoteController{manifest: centralManifest()}
	options := ControlPlaneOptions{Extensions: offer(newCentralTool("memory_lookup", &[]string{}))}
	request := CommandRequest{Message: "/review", RunSpec: RunSpec{ConversationID: "conversation"}}
	environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), options)
	_, err := environment.ExecuteCommand(t.Context(), request)
	require.NoError(t, err)
	assert.Contains(t, environment.Manifest().ToolNames(), "memory_lookup")
	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
	require.NoError(t, err)
	assert.Equal(t, tooltypes.OutcomeBlockedByRecipe, execution.StructuredResult.Outcome, "the command's tool list applies here too")

	controller.openErr = errors.New("runner is offline")
	closed := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), options)
	_, err = closed.ExecuteCommand(t.Context(), request)
	require.ErrorContains(t, err, "runner is offline")
	assert.Empty(t, closed.Manifest())
}

func TestControlPlaneEnvironmentKeepsToolsAfterReload(t *testing.T) {
	controller := &reloadRemoteController{fakeRemoteController: fakeRemoteController{manifest: runnerpayload.Manifest{
		RunID: "run", EnvironmentRevision: 1, Tools: []runnerpayload.ToolDefinition{{Name: "old_tool"}},
		Capabilities: runnerpayload.EnvironmentCapabilities{EnvironmentReload: true},
	}}}
	controller.reload = func(context.Context, protocol.RunReloadParams) (runnerpayload.RunReloadResult, error) {
		fresh := controller.manifest
		fresh.EnvironmentRevision = 2
		fresh.Tools = []runnerpayload.ToolDefinition{{Name: "new_tool"}}
		return runnerpayload.RunReloadResult{Manifest: fresh}, nil
	}
	central, failure := "memory_lookup", errors.New("server extension broken: no such file")
	environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), ControlPlaneOptions{
		Extensions: func() []tooltypes.Tool { return []tooltypes.Tool{newCentralTool(central, &[]string{})} },
		ReloadExtensions: func(context.Context) error {
			central = "added_later"
			return failure
		},
	})
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
	require.NoError(t, err)
	_, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: ReloadResourcesToolName, Input: "{}"}, nil)
	require.NoError(t, err)
	outcome, err := environment.ReloadPendingResources(t.Context())
	require.NoError(t, err)
	require.True(t, outcome.Reloaded)
	assert.Equal(t, []string{"added_later", "new_tool", ReloadResourcesToolName}, environment.Manifest().ToolNames())
	assert.Contains(t, outcome.Message, "keep running as before:\nserver extension broken: no such file")
	require.NoError(t, environment.Close(t.Context()))

	// /reload opens a run only to reload, and reports a failure as the runner does.
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation", Reload: true})
	require.ErrorIs(t, err, failure)
	require.NoError(t, environment.Close(t.Context()))
	controller.openErr = errors.New("broken extension on the runner")
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation", Reload: true})
	require.ErrorIs(t, err, controller.openErr)
	require.ErrorIs(t, err, failure, "one side's failure does not hide the other's")
	failure, central = nil, "memory_lookup"
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation", Reload: true})
	require.ErrorIs(t, err, controller.openErr)
	assert.Equal(t, "added_later", central, "the server's extensions reload regardless")
	controller.openErr = nil
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation", Reload: true})
	require.NoError(t, err)
}
