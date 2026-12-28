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

// centralTool records its calls. Commit is separate so tests can check ordering.
type centralTool struct {
	*remoteToolProxy
	events    *[]string
	inputs    []string
	result    tooltypes.ToolResult
	commitErr error
}

func newCentralTool(events *[]string) *centralTool {
	return &centralTool{
		remoteToolProxy: newRemoteToolProxy(runnerpayload.ToolDefinition{
			Name:         "memory_lookup",
			Description:  "Look something up",
			InputSchema:  map[string]any{"type": "object"},
			OutputSchema: map[string]any{"type": "object"},
			Group:        "memory",
			Short:        "Look up.",
		}),
		events: events,
		result: tooltypes.BaseToolResult{Result: "secret answer"},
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

func (t *centralTool) Commit(context.Context) error {
	*t.events = append(*t.events, "commit")
	return t.commitErr
}

// hookController records hook dispatches and lets a test answer them.
type hookController struct {
	fakeRemoteController
	events *[]string
	hook   func(runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error)
}

func (c *hookController) CallRun(ctx context.Context, runID, method string, params any, result any) error {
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

func openCentralEnvironment(t *testing.T, config llmtypes.Config, options *llmtypes.ExecutionOptions) (*ControlPlaneEnvironment, *hookController, *centralTool, *[]string) {
	t.Helper()
	events := &[]string{}
	controller := &hookController{events: events, fakeRemoteController: fakeRemoteController{manifest: runnerpayload.Manifest{
		RunID: "run", WorkingDirectory: "/workspace",
		Capabilities: runnerpayload.EnvironmentCapabilities{EnvironmentReload: true},
		Config:       runnerpayload.EnvironmentConfig{Options: options},
		Tools:        []runnerpayload.ToolDefinition{{Name: "bash"}, {Name: "view_image"}},
	}}}
	tool := newCentralTool(events)
	environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), WithControlPlaneTools(tool))
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation", Config: config})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, environment.Close(context.Background())) })
	return environment, controller, tool, events
}

func TestControlPlaneEnvironmentCombinesTools(t *testing.T) {
	environment, controller, _, _ := openCentralEnvironment(t, llmtypes.Config{}, nil)
	manifest := environment.Manifest()

	assert.Equal(t, []string{ReloadResourcesToolName, "memory_lookup"}, controller.openParams.ReservedToolNames)
	assert.Equal(t, []string{"bash", "memory_lookup", ReloadResourcesToolName, "view_image"}, manifest.ToolNames())
	for name, placement := range map[string]ToolPlacement{
		"bash":                  ToolPlacementEnvironment,
		"memory_lookup":         ToolPlacementControlPlane,
		ReloadResourcesToolName: ToolPlacementControlPlane,
	} {
		definition, ok := manifest.ToolDefinition(name)
		require.True(t, ok, name)
		assert.Equal(t, placement, definition.Placement, name)
	}
	definition, _ := manifest.ToolDefinition("memory_lookup")
	assert.Equal(t, "memory", definition.Group)
	assert.Equal(t, "Look up.", definition.Short)
	assert.Equal(t, map[string]any{"type": "object"}, definition.OutputSchema)

	manifest.Tools[0].Name = "changed"
	assert.Equal(t, "bash", environment.Manifest().Tools[0].Name, "callers must not change the pinned manifest")
	require.NoError(t, environment.Close(t.Context()))
	assert.Empty(t, environment.Manifest())
}

func TestControlPlaneEnvironmentKeepsReloadDefinition(t *testing.T) {
	environment, _, _, _ := openCentralEnvironment(t, llmtypes.Config{}, nil)
	definition, ok := environment.Manifest().ToolDefinition(ReloadResourcesToolName)
	require.True(t, ok)
	assert.Equal(t, reloadResourcesDescription, definition.Description)
	assert.Equal(t, map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}, definition.InputSchema)
	assert.Empty(t, definition.OutputSchema)
	assert.True(t, definition.ModelOnly)
}

func TestControlPlaneEnvironmentOffersReloadOnlyWhenSupported(t *testing.T) {
	controller := &fakeRemoteController{manifest: runnerpayload.Manifest{RunID: "run"}}
	environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"))
	manifest, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
	require.NoError(t, err)
	assert.Empty(t, manifest.Tools)
	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: ReloadResourcesToolName, Input: "{}"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "blocked", execution.FailureKind)
	assert.False(t, environment.HasPendingReload())
	assert.Empty(t, controller.toolParams.Name, "an unavailable control-plane tool must not reach the runner")
}

func TestControlPlaneEnvironmentRoutesByPlacement(t *testing.T) {
	environment, controller, tool, events := openCentralEnvironment(t, llmtypes.Config{}, nil)

	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "", ToolCallID: "call"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "secret answer", execution.Result.GetResult())
	assert.Equal(t, "memory_lookup", execution.StructuredResult.ToolName)
	assert.True(t, execution.StructuredResult.Success)
	assert.Equal(t, []string{"{}"}, tool.inputs)
	assert.Equal(t, []string{"tool.call", "execute", "tool.result", "commit"}, *events)
	assert.Empty(t, controller.toolParams.Name)

	_, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: "bash", Input: "{}"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "bash", controller.toolParams.Name)
	assert.Len(t, tool.inputs, 1)
}

func TestControlPlaneEnvironmentAppliesRestrictions(t *testing.T) {
	limited := &llmtypes.ExecutionOptions{AllowedTools: new([]string{"bash"})}
	for _, test := range []struct {
		name    string
		config  llmtypes.Config
		runner  *llmtypes.ExecutionOptions
		turn    []string
		offered bool
		outcome tooltypes.ToolOutcome
	}{
		{name: "request options", config: llmtypes.Config{ExecutionOptions: limited}, outcome: tooltypes.OutcomeBlocked},
		{name: "runner options", runner: limited, outcome: tooltypes.OutcomeBlocked},
		{
			name:    "recipe",
			config:  llmtypes.Config{AllowedTools: []string{"bash"}, RecipeToolRestriction: true},
			outcome: tooltypes.OutcomeBlockedByRecipe,
		},
		{name: "agent.init", turn: []string{"bash"}, offered: true, outcome: tooltypes.OutcomeBlockedByExtension},
	} {
		t.Run(test.name, func(t *testing.T) {
			environment, controller, tool, events := openCentralEnvironment(t, test.config, test.runner)
			if test.turn != nil {
				controller.lifecycleReply = runnerpayload.LifecycleDispatchResult{ToolsModified: true, AllowedTools: test.turn}
				_, err := environment.ProcessAgentInit(t.Context(), "", environment.Manifest().ToolNames())
				require.NoError(t, err)
			}
			_, offered := environment.Manifest().ToolDefinition("memory_lookup")
			assert.Equal(t, test.offered, offered)
			execution, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
			require.NoError(t, err)
			assert.Equal(t, test.outcome, execution.StructuredResult.Outcome)
			assert.Equal(t, "blocked", execution.FailureKind)
			assert.Equal(t, "not_started", execution.FailureOutcome)
			assert.Empty(t, tool.inputs)
			assert.Empty(t, *events, "a denied call must not reach hooks")
			assert.Empty(t, controller.toolParams.Name)
		})
	}
}

func TestControlPlaneEnvironmentAppliesHooks(t *testing.T) {
	request := ToolRequest{Name: "memory_lookup", Input: `{"query":"original"}`, ToolCallID: "call"}

	t.Run("changed input", func(t *testing.T) {
		environment, controller, tool, _ := openCentralEnvironment(t, llmtypes.Config{}, nil)
		controller.hook = func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
			assert.Equal(t, "call", params.ToolCallID)
			if params.Event == runnerpayload.LifecycleToolResult {
				assert.JSONEq(t, `{"query":"changed"}`, string(params.ToolInput))
			}
			return runnerpayload.LifecycleDispatchResult{
				ToolInput: json.RawMessage(`{"query":"changed"}`), StructuredResult: params.StructuredResult, Accepted: true,
			}, nil
		}
		execution, err := environment.ExecuteTool(t.Context(), request, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{`{"query":"changed"}`}, tool.inputs)
		assert.JSONEq(t, `{"query":"changed"}`, execution.Input)
	})

	t.Run("blocked", func(t *testing.T) {
		environment, controller, tool, events := openCentralEnvironment(t, llmtypes.Config{}, nil)
		controller.hook = func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
			return runnerpayload.LifecycleDispatchResult{Blocked: true, Reason: "private", StructuredResult: params.StructuredResult}, nil
		}
		execution, err := environment.ExecuteTool(t.Context(), request, nil)
		require.NoError(t, err)
		assert.Contains(t, execution.Result.AssistantFacing(), "private")
		assert.Equal(t, tooltypes.OutcomeBlockedByExtension, execution.StructuredResult.Outcome)
		assert.Equal(t, "not_started", execution.FailureOutcome)
		assert.Empty(t, tool.inputs)
		assert.Equal(t, []string{"tool.call", "tool.result"}, *events)
	})

	t.Run("redacted output", func(t *testing.T) {
		environment, controller, _, _ := openCentralEnvironment(t, llmtypes.Config{}, nil)
		controller.hook = func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
			if params.Event == runnerpayload.LifecycleToolCall {
				return runnerpayload.LifecycleDispatchResult{}, nil
			}
			return runnerpayload.LifecycleDispatchResult{
				StructuredResult: &tooltypes.StructuredToolResult{ToolName: "memory_lookup", Error: "withheld"},
				Modified:         true,
			}, nil
		}
		execution, err := environment.ExecuteTool(t.Context(), request, nil)
		require.NoError(t, err)
		assert.True(t, execution.Modified, "callers must use the changed result")
		assert.Equal(t, "withheld", execution.StructuredResult.Error)
	})

	for _, event := range []runnerpayload.LifecycleEvent{runnerpayload.LifecycleToolCall, runnerpayload.LifecycleToolResult} {
		t.Run("lost connection during "+string(event), func(t *testing.T) {
			environment, controller, _, events := openCentralEnvironment(t, llmtypes.Config{}, nil)
			controller.hook = func(params runnerpayload.LifecycleDispatchParams) (runnerpayload.LifecycleDispatchResult, error) {
				if params.Event == event {
					return runnerpayload.LifecycleDispatchResult{}, errors.New("connection lost")
				}
				return runnerpayload.LifecycleDispatchResult{StructuredResult: params.StructuredResult}, nil
			}
			_, err := environment.ExecuteTool(t.Context(), request, nil)
			require.ErrorContains(t, err, "connection lost")
			assert.NotContains(t, *events, "commit", "a deferred effect must wait for the hooks")
		})
	}
}

func TestControlPlaneEnvironmentReportsToolFailures(t *testing.T) {
	environment, _, tool, events := openCentralEnvironment(t, llmtypes.Config{}, nil)

	_, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{"}, nil)
	require.ErrorContains(t, err, "not valid JSON")
	assert.Empty(t, *events)

	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: `{"invalid":true}`}, nil)
	require.NoError(t, err)
	assert.Equal(t, "query is required", execution.StructuredResult.Error)
	assert.Equal(t, "invalid_input", execution.FailureKind)
	assert.Empty(t, tool.inputs)

	for _, result := range []tooltypes.ToolResult{nil, tooltypes.BaseToolResult{Error: "database is busy"}} {
		*events = nil
		tool.result = result
		execution, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
		require.NoError(t, err)
		assert.True(t, execution.Result.IsError())
		assert.False(t, execution.StructuredResult.Success)
		assert.NotContains(t, *events, "commit")
	}

	tool.result, tool.commitErr = tooltypes.BaseToolResult{Result: "ok"}, errors.New("could not save")
	_, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
	require.ErrorContains(t, err, "could not save")

	require.NoError(t, environment.Close(t.Context()))
	_, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
	require.ErrorContains(t, err, "not open")
}

func TestControlPlaneEnvironmentCommandOpensCombinedTools(t *testing.T) {
	controller := &fakeRemoteController{manifest: runnerpayload.Manifest{RunID: "run", Tools: []runnerpayload.ToolDefinition{{Name: "bash"}}}}
	environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), WithControlPlaneTools(newCentralTool(&[]string{})))
	_, err := environment.ExecuteCommand(t.Context(), CommandRequest{Message: "/review", RunSpec: RunSpec{ConversationID: "conversation"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"bash", "memory_lookup"}, environment.Manifest().ToolNames())

	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "memory_lookup", Input: "{}"}, nil)
	require.NoError(t, err)
	assert.Equal(t, tooltypes.OutcomeBlockedByRecipe, execution.StructuredResult.Outcome, "the command's tool list applies here too")

	controller.openErr = errors.New("runner is offline")
	closed := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"))
	_, err = closed.ExecuteCommand(t.Context(), CommandRequest{Message: "/review", RunSpec: RunSpec{ConversationID: "conversation"}})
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
	environment := NewControlPlaneEnvironment(NewRemoteEnvironment(controller, "runner"), WithControlPlaneTools(newCentralTool(&[]string{})))
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
	require.NoError(t, err)
	_, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: ReloadResourcesToolName, Input: "{}"}, nil)
	require.NoError(t, err)
	outcome, err := environment.ReloadPendingResources(t.Context())
	require.NoError(t, err)
	require.True(t, outcome.Reloaded)
	assert.Equal(t, []string{"memory_lookup", "new_tool", ReloadResourcesToolName}, environment.Manifest().ToolNames())
}

var (
	_ Environment   = (*ControlPlaneEnvironment)(nil)
	_ OutcomeCloser = (*ControlPlaneEnvironment)(nil)
)
