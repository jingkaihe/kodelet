package agentenv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	runnerpayload "github.com/jingkaihe/kodelet/pkg/runner/protocol/payload"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRemoteController struct {
	manifest       runnerpayload.Manifest
	openErr        error
	callErr        error
	executeErr     error
	cancelErr      error
	closeErr       error
	omitStructured bool
	lifecycleReply any
	openRunnerID   string
	openParams     protocol.RunOpenParams
	calls          []string
	toolParams     runnerpayload.ToolExecuteParams
	canceledRunID  string
	closedRunID    string
	closedStatus   protocol.RunStatus
	closedError    error
	closedOutcome  llmtypes.AgentRunOutcome
	closeContext   context.Context
}

func (c *fakeRemoteController) OpenRun(_ context.Context, runnerID string, params protocol.RunOpenParams) (runnerpayload.Manifest, error) {
	c.openRunnerID = runnerID
	c.openParams = params
	return c.manifest, c.openErr
}

func (*fakeRemoteController) ReloadRun(context.Context, protocol.RunReloadParams) (runnerpayload.RunReloadResult, error) {
	return runnerpayload.RunReloadResult{}, errors.New("reload not supported")
}

func (c *fakeRemoteController) CallRun(_ context.Context, _ string, method string, params any, result any) error {
	c.calls = append(c.calls, method)
	if c.callErr != nil {
		return c.callErr
	}
	switch method {
	case protocol.MethodCommandExecute:
		return assignRemoteResult(result, runnerpayload.CommandExecuteResult{
			Matched:         true,
			Action:          string(CommandActionRunAgent),
			CommandName:     "review",
			Prompt:          "review this",
			Display:         "Please review this",
			DisplayOverride: true,
			RecipeName:      "review",
			AllowedTools:    []string{"file_read"},
		})
	case protocol.MethodLifecycleDispatch:
		if c.lifecycleReply != nil {
			return assignRemoteResult(result, c.lifecycleReply)
		}
		value := params.(runnerpayload.LifecycleDispatchParams)
		response := runnerpayload.LifecycleDispatchResult{}
		switch value.Event {
		case runnerpayload.LifecycleUserMessage:
			response.Message = "modified: " + value.Message
		case runnerpayload.LifecycleAgentInit:
			response.SystemPrompt = value.SystemPrompt + "\npatched"
			response.AllowedTools = []string{"file_read"}
			response.ToolsModified = true
		case runnerpayload.LifecycleAgentEnd, runnerpayload.LifecycleTurnEnd:
			response.FollowUps = []extensions.FollowUpMessage{{FollowUp: extensions.FollowUp{Text: "follow up", Visibility: "hidden", Key: "mailbox", Revision: 42}, ExtensionID: "test"}}
		case runnerpayload.LifecycleToolCall:
			response.ToolInput = json.RawMessage(`{"path":"changed"}`)
		case runnerpayload.LifecycleToolUpdate, runnerpayload.LifecycleToolResult:
			if !c.omitStructured {
				response.StructuredResult = value.StructuredResult
			}
			response.Accepted = true
		}
		return assignRemoteResult(result, response)
	default:
		return nil
	}
}

func (c *fakeRemoteController) ExecuteTool(_ context.Context, params runnerpayload.ToolExecuteParams, updates func(runnerpayload.ToolUpdateParams)) (runnerpayload.ToolExecuteResult, error) {
	c.toolParams = params
	if c.executeErr != nil {
		return runnerpayload.ToolExecuteResult{}, c.executeErr
	}
	structured := tooltypes.StructuredToolResult{ToolName: params.Name, Success: true, Timestamp: time.Unix(1, 0).UTC()}
	if updates != nil {
		updates(runnerpayload.ToolUpdateParams{
			RunID:      params.RunID,
			ToolCallID: params.ToolCallID,
			Sequence:   1,
			Result: runnerpayload.ToolResult{
				AssistantFacing: "partial",
				Structured:      structured,
			},
			Modified: true,
		})
	}
	return runnerpayload.ToolExecuteResult{
		Input: json.RawMessage(`{"path":"effective"}`),
		Result: runnerpayload.ToolResult{
			AssistantFacing: "complete",
			Structured:      structured,
			ContentParts: []tooltypes.ToolResultContentPart{{
				Type: tooltypes.ToolResultContentPartTypeText,
				Text: "rich",
			}},
		},
		Modified: true,
	}, nil
}

func (c *fakeRemoteController) CancelRun(_ context.Context, runID, _ string) error {
	c.canceledRunID = runID
	return c.cancelErr
}

func (c *fakeRemoteController) CloseRun(_ context.Context, runID string, status protocol.RunStatus, runErr error) error {
	c.closedRunID = runID
	c.closedStatus = status
	c.closedError = runErr
	return c.closeErr
}

func (c *fakeRemoteController) CloseRunWithOutcome(ctx context.Context, runID string, outcome llmtypes.AgentRunOutcome) error {
	c.closedOutcome = outcome
	c.closeContext = ctx
	var runErr error
	if outcome.Error != "" {
		runErr = errors.New(outcome.Error)
	}
	return c.CloseRun(ctx, runID, protocol.RunStatus(outcome.Status), runErr)
}

func assignRemoteResult(target any, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(payload, target)
}

type reloadRemoteController struct {
	fakeRemoteController
	reload  func(context.Context, protocol.RunReloadParams) (runnerpayload.RunReloadResult, error)
	blocked bool
}

func (c *reloadRemoteController) ReloadRun(ctx context.Context, params protocol.RunReloadParams) (runnerpayload.RunReloadResult, error) {
	return c.reload(ctx, params)
}

func (c *reloadRemoteController) CallRun(ctx context.Context, runID, method string, params any, result any) error {
	if value, ok := params.(runnerpayload.LifecycleDispatchParams); ok && value.Event == runnerpayload.LifecycleToolCall {
		return assignRemoteResult(result, runnerpayload.LifecycleDispatchResult{
			ToolInput: value.ToolInput, Blocked: c.blocked, Reason: "blocked by policy",
		})
	}
	return c.fakeRemoteController.CallRun(ctx, runID, method, params, result)
}

func TestRemoteEnvironmentDeferredReload(t *testing.T) {
	for _, outcome := range []string{"success", "extension failed", "refused", "failed", "canceled", "invalid manifest"} {
		t.Run(outcome, func(t *testing.T) {
			controller := &reloadRemoteController{fakeRemoteController: fakeRemoteController{manifest: runnerpayload.Manifest{
				RunID: "run", EnvironmentRevision: 1, WorkingDirectory: "/workspace",
				Capabilities: runnerpayload.EnvironmentCapabilities{EnvironmentReload: true},
				Tools:        []runnerpayload.ToolDefinition{{Name: "old_tool"}},
			}}}
			environment := NewRemoteEnvironment(controller, "runner", WithRemoteRunIDGenerator(func() (string, error) { return "run", nil }))
			manifest, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
			require.NoError(t, err)
			require.True(t, controller.openParams.EnvironmentReload)
			assert.Equal(t, []string{ReloadResourcesToolName}, controller.openParams.ReservedToolNames)
			definition, ok := manifest.ToolDefinition(ReloadResourcesToolName)
			require.True(t, ok)
			assert.True(t, definition.ModelOnly)
			assert.True(t, tooltypes.IsModelOnly(definition.Tool))
			assert.Equal(t, ToolPlacementControlPlane, definition.Placement)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			called := false
			controller.reload = func(_ context.Context, params protocol.RunReloadParams) (runnerpayload.RunReloadResult, error) {
				called = true
				assert.Equal(t, protocol.RunReloadParams{RunID: "run", ExpectedEnvironmentRevision: 1}, params)
				_, _, err := environment.activeRunSnapshot()
				assert.ErrorContains(t, err, "reloading")
				switch outcome {
				case "refused":
					return runnerpayload.RunReloadResult{Refusal: "background workers retained"}, nil
				case "failed":
					return runnerpayload.RunReloadResult{}, errors.New("connection lost")
				case "canceled":
					cancel()
				}
				fresh := controller.manifest
				fresh.EnvironmentRevision = 2
				fresh.Tools = []runnerpayload.ToolDefinition{{Name: "new_tool"}}
				fresh.Config.SystemPromptContent = "fresh instructions"
				if outcome == "invalid manifest" {
					fresh.ContextFiles = []runnerpayload.ContextFile{{Path: ""}}
				}
				result := runnerpayload.RunReloadResult{Manifest: fresh}
				if outcome == "extension failed" {
					result.Warning = "failed to initialize extension broken: exit status 1"
				}
				return result, nil
			}
			request := ToolRequest{Name: ReloadResourcesToolName, Input: "{}", ToolCallID: "reload-call"}
			controller.blocked = true
			execution, err := environment.ExecuteTool(ctx, request, nil)
			require.NoError(t, err)
			assert.True(t, execution.Result.IsError())
			assert.Equal(t, tooltypes.OutcomeBlockedByExtension, execution.StructuredResult.Outcome)
			assert.False(t, environment.HasPendingReload())
			controller.blocked = false
			execution, err = environment.ExecuteTool(ctx, request, nil)
			require.NoError(t, err)
			assert.Contains(t, execution.Result.GetResult(), "Reload requested")
			assert.False(t, called, "tool only queues; reload must not run inside its own batch")
			require.True(t, environment.HasPendingReload())
			reloadOutcome, err := environment.ReloadPendingResources(ctx)
			reloaded, message := reloadOutcome.Reloaded, reloadOutcome.Message
			require.True(t, called)
			assert.False(t, environment.HasPendingReload())
			assert.Equal(t, "run", environment.RunID())
			assert.Equal(t, int64(1), manifest.EnvironmentRevision, "old snapshots remain immutable")
			switch outcome {
			case "success", "extension failed":
				require.NoError(t, err)
				assert.True(t, reloaded)
				assert.Contains(t, message, "reloaded")
				if outcome == "extension failed" {
					assert.Contains(t, message, "failed to initialize extension broken: exit status 1")
					assert.Contains(t, message, "call reload_resources again")
					assert.Equal(t, "Resources reloaded; some extensions failed to start", reloadOutcome.Display)
				} else {
					assert.Equal(t, ResourcesReloadedDisplay, reloadOutcome.Display)
				}
				assert.Equal(t, int64(2), environment.Manifest().EnvironmentRevision)
				assert.Contains(t, environment.Manifest().ToolNames(), "new_tool")
				assert.NotContains(t, environment.Manifest().ToolNames(), "old_tool")
				assert.Equal(t, "fresh instructions", environment.Manifest().Config.SystemPromptContent)
				_, err = environment.ExecuteTool(ctx, ToolRequest{Name: "new_tool", Input: "{}", ToolCallID: "next"}, nil)
				require.NoError(t, err)
				assert.Equal(t, int64(2), controller.toolParams.EnvironmentRevision)
			case "refused":
				require.NoError(t, err)
				assert.False(t, reloaded)
				assert.Contains(t, message, "background workers")
				assert.Equal(t, "Resource reload refused: background workers retained", reloadOutcome.Display)
				assert.Equal(t, manifest, environment.Manifest())
				_, _, err = environment.activeRunSnapshot()
				require.NoError(t, err)
			default:
				require.Error(t, err)
				reloadErr := err
				assert.False(t, reloaded)
				assert.Equal(t, manifest, environment.Manifest())
				_, _, err = environment.activeRunSnapshot()
				require.Error(t, err, "uncertain reload must fence subsequent execution")
				require.NoError(t, environment.CloseWithError(context.WithoutCancel(ctx), reloadErr))
				assert.Equal(t, "run", controller.canceledRunID, "failed handoff must revoke replacement workers before close")
				assert.NotEqual(t, protocol.RunStatusSucceeded, controller.closedStatus)
			}
		})
	}
}

func TestRemoteCodeExecutionCapabilityAndHostAuthorization(t *testing.T) {
	for _, supported := range []bool{false, true} {
		t.Run(map[bool]string{false: "old runner", true: "supported"}[supported], func(t *testing.T) {
			controller := &fakeRemoteController{manifest: runnerpayload.Manifest{
				ProtocolVersion: protocol.Version, RunnerID: "runner", RunID: "run", Digest: "manifest-digest",
				Generation: 1, WorkingDirectory: "/runner/workspace",
				Capabilities: runnerpayload.EnvironmentCapabilities{CodeExecution: supported},
				Config:       runnerpayload.EnvironmentConfig{CodeMode: "only"},
				Tools: []runnerpayload.ToolDefinition{
					{Name: "code_execute", Placement: "environment"},
					{Name: "lookup", Placement: "environment", Group: "mcp/test", OutputSchema: map[string]any{"type": "object"}},
					{Name: "skill", Placement: "environment", ModelOnly: true},
					{Name: "summarized", Placement: "environment", Short: "Do one thing."},
				},
			}}
			environment := NewRemoteEnvironment(controller, "runner", WithRemoteRunIDGenerator(func() (string, error) { return "run", nil }))
			manifest, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
			if !supported {
				require.ErrorContains(t, err, "code_mode only requires a runner with code execution support")
				assert.False(t, environment.IsOpen())
				assert.Equal(t, protocol.RunStatusFailed, controller.closedStatus)
				return
			}
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, environment.Close(t.Context())) })
			assert.True(t, controller.openParams.CodeExecution, "daemon must negotiate support")
			_, found := manifest.ToolDefinition("code_execute")
			assert.Equal(t, supported, found)
			lookup, found := manifest.ToolDefinition("lookup")
			require.True(t, found)
			assert.Equal(t, "mcp/test", lookup.Group)
			assert.Equal(t, "mcp/test", lookup.Tool.(tooltypes.ToolGroupProvider).ToolGroup())
			assert.Equal(t, map[string]any{"type": "object"}, tooltypes.OutputSchemaForTool(lookup.Tool))
			assert.False(t, lookup.ModelOnly)
			skill, found := manifest.ToolDefinition("skill")
			require.True(t, found)
			assert.True(t, skill.ModelOnly)
			assert.True(t, tooltypes.IsModelOnly(skill.Tool), "the proxy keeps the model-only trait")
			summarized, found := manifest.ToolDefinition("summarized")
			require.True(t, found)
			assert.Equal(t, "Do one thing.", summarized.Short)
			assert.Equal(t, "Do one thing.", tooltypes.ShortForTool(summarized.Tool))
			assert.Equal(t, "only", manifest.Config.CodeMode)
			request := ToolRequest{Name: "code_execute", Input: `{"code":"return 1"}`, ToolCallID: "parent"}
			_, err = environment.ExecuteTool(t.Context(), request, nil)
			require.Error(t, err, "missing host authorization must fail closed")
			request.CallableTools = new([]string{})
			_, err = environment.ExecuteTool(t.Context(), request, nil)
			require.NoError(t, err)
			require.NotNil(t, controller.toolParams.CallableTools)
			assert.Empty(t, *controller.toolParams.CallableTools)
			assert.Equal(t, "manifest-digest", controller.toolParams.ManifestDigest)
		})
	}
}

func TestRemoteEnvironmentSendsResolvedProfile(t *testing.T) {
	for _, test := range []struct {
		name     string
		profile  string
		override *string
		toolMode *llmtypes.ToolMode
	}{
		{name: "shared settings"},
		{name: "ordinary default name", profile: "default"},
		{name: "named profile", profile: "deep"},
		{name: "removed profile uses shared settings", profile: "removed", override: new(" ")},
		{name: "explicit named override", profile: "deep", override: new(" default ")},
		{
			name:     "extension full mode",
			profile:  "rush",
			override: new(""),
			toolMode: new(llmtypes.ToolModeFull),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			controller := &fakeRemoteController{manifest: runnerpayload.Manifest{
				ProtocolVersion: protocol.Version, RunnerID: "runner", RunID: "run",
				Generation: 1, WorkingDirectory: "/runner/workspace",
			}}
			environment := NewRemoteEnvironment(controller, "runner", WithRemoteRunIDGenerator(func() (string, error) { return "run", nil }))
			if test.override != nil {
				WithRemoteModelProfile(*test.override)(environment)
			}
			spec := RunSpec{
				ConversationID:     "saved",
				EnvironmentProfile: "review",
				Config: llmtypes.Config{
					Profile:           test.profile,
					Provider:          "openai",
					Model:             "saved-model",
					ToolMode:          llmtypes.ToolModeFull,
					ExtensionToolMode: test.toolMode,
				},
			}
			before := spec.Clone()
			_, err := environment.Open(t.Context(), spec)
			require.NoError(t, err)
			assert.Equal(t, test.profile, controller.openParams.Agent.Profile)
			if test.override == nil {
				assert.Nil(t, controller.openParams.ConfigProfile)
			} else {
				assert.Equal(t, new(strings.TrimSpace(*test.override)), controller.openParams.ConfigProfile)
			}
			assert.Equal(t, test.toolMode, controller.openParams.ToolMode,
				"only explicitly declared extension modes override runner defaults")
			assert.Equal(t, "review", controller.openParams.Agent.EnvironmentProfile)
			assert.Equal(t, "openai", controller.openParams.Agent.Provider)
			assert.Equal(t, "saved-model", controller.openParams.Agent.Model)
			assert.Equal(t, before, spec, "environment selection must not rewrite immutable model identity")
			require.NoError(t, environment.Close(t.Context()))
		})
	}
}

func TestRemoteEnvironmentSendsClockGrantWithoutModelSettings(t *testing.T) {
	for _, tc := range []struct {
		name, effort, platform string
		options                *llmtypes.ExecutionOptions
		want                   bool
	}{
		{"persistent Codex", "persistent", "codex", nil, true},
		{"normal Codex", "max", "codex", nil, false},
		{"other platform", "persistent", "openai", nil, false},
		{"weak model", "persistent", "codex", &llmtypes.ExecutionOptions{UseWeakModel: new(true)}, false},
		{"no tools", "persistent", "codex", &llmtypes.ExecutionOptions{NoTools: new(true)}, false},
		{"no clocks", "persistent", "codex", &llmtypes.ExecutionOptions{AllowedTools: new([]string{"bash"})}, false},
		{"sleep only", "persistent", "codex", &llmtypes.ExecutionOptions{AllowedTools: new([]string{"clock_sleep"})}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			controller := &fakeRemoteController{manifest: runnerpayload.Manifest{
				ProtocolVersion: protocol.Version, RunnerID: "runner", RunID: "run",
				Generation: 1, WorkingDirectory: "/runner/workspace",
			}}
			environment := NewRemoteEnvironment(controller, "runner", WithRemoteRunIDGenerator(func() (string, error) { return "run", nil }))
			_, err := environment.Open(t.Context(), RunSpec{
				ConversationID: "saved",
				Config: llmtypes.Config{
					Provider:         "openai",
					Model:            "gpt-6.3-astra",
					OpenAI:           &llmtypes.OpenAIConfig{Platform: tc.platform},
					ReasoningEffort:  tc.effort,
					ExecutionOptions: tc.options,
				},
			})
			require.NoError(t, err)
			assert.Equal(t, tc.want, controller.openParams.ClockTools)
			assert.False(t, controller.openParams.Options.HasModelOptions())
			require.NoError(t, controller.openParams.Validate())
			require.NoError(t, environment.Close(t.Context()))
		})
	}
}

func TestRemoteEnvironmentSendsFilesystemSearchSelection(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config llmtypes.Config
		want   *bool
	}{
		{"selected", llmtypes.Config{EnableFSSearchTools: true}, new(true)},
		{"runner default", llmtypes.Config{}, nil},
		{
			"inherited restriction",
			llmtypes.Config{EnableFSSearchTools: true, ExecutionOptions: &llmtypes.ExecutionOptions{EnableFSSearchTools: new(false)}},
			new(false),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			controller := &fakeRemoteController{manifest: runnerpayload.Manifest{
				ProtocolVersion: protocol.Version, RunnerID: "runner", RunID: "run",
				Generation: 1, WorkingDirectory: "/runner/workspace",
			}}
			environment := NewRemoteEnvironment(controller, "runner", WithRemoteRunIDGenerator(func() (string, error) { return "run", nil }))
			_, err := environment.Open(t.Context(), RunSpec{ConversationID: "saved", Config: tt.config})
			require.NoError(t, err)
			require.NotNil(t, controller.openParams.Options)
			assert.Equal(t, tt.want, controller.openParams.Options.EnableFSSearchTools)
			require.NoError(t, environment.Close(t.Context()))
		})
	}
}

func TestRemoteEnvironmentAgentInitTurnPermissions(t *testing.T) {
	controller := &fakeRemoteController{manifest: runnerpayload.Manifest{
		Capabilities: runnerpayload.EnvironmentCapabilities{CodeExecution: true, EnvironmentReload: true},
		Tools:        []runnerpayload.ToolDefinition{{Name: "clock_now"}, {Name: "code_execute"}},
	}}
	environment := NewRemoteEnvironment(controller, "runner")
	manifest, err := environment.Open(t.Context(), RunSpec{ConversationID: "saved"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, environment.Close(t.Context())) })
	initTurn := func(result runnerpayload.LifecycleDispatchResult) AgentInitDecision {
		t.Helper()
		controller.lifecycleReply = result // The fake controller round-trips the response through JSON.
		decision, err := environment.ProcessAgentInit(t.Context(), "prompt", manifest.ToolNames())
		require.NoError(t, err)
		return decision
	}
	for _, list := range [][]string{nil, {}} {
		decision := initTurn(runnerpayload.LifecycleDispatchResult{ToolsModified: true, AllowedTools: list})
		assert.Equal(t, []string{}, decision.AllowedTools)
		for _, name := range manifest.ToolNames() {
			out, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: name, Input: `{}`}, nil)
			require.NoError(t, err)
			assert.Equal(t, "blocked", out.FailureKind)
			assert.Equal(t, "not_started", out.FailureOutcome)
		}
		assert.Empty(t, controller.toolParams.Name)
		assert.False(t, environment.HasPendingReload())
	}
	initTurn(runnerpayload.LifecycleDispatchResult{ToolsModified: true, AllowedTools: []string{"code_execute"}})
	request := ToolRequest{Name: "code_execute", Input: `{}`, CallableTools: new([]string{"clock_now"})}
	_, err = environment.ExecuteTool(t.Context(), request, nil)
	require.NoError(t, err)
	assert.Equal(t, new([]string{}), controller.toolParams.CallableTools)

	initTurn(runnerpayload.LifecycleDispatchResult{})
	_, err = environment.ExecuteTool(t.Context(), request, nil)
	require.NoError(t, err)
	assert.Equal(t, new([]string{"clock_now"}), controller.toolParams.CallableTools)
}

func TestRemoteEnvironmentProxiesPinnedRunnerContract(t *testing.T) {
	contextContent := "# Runner instructions"
	controller := &fakeRemoteController{}
	controller.manifest = runnerpayload.Manifest{
		ProtocolVersion:  protocol.Version,
		RunnerID:         "runner-1",
		RunID:            "run-1",
		Generation:       3,
		WorkingDirectory: "/runner/workspace",
		ContextFiles: []runnerpayload.ContextFile{{
			Path:    "/runner/workspace/AGENTS.md",
			Content: contextContent,
			Digest:  remoteContentDigest(contextContent),
		}},
		Tools: []runnerpayload.ToolDefinition{
			{
				Name:        "file_read",
				Description: "Read a runner file",
				InputSchema: map[string]any{"type": "object"},
				Placement:   string(ToolPlacementEnvironment),
			},
			{
				Name:        "read_conversation",
				Description: "Read a conversation using an extension",
				InputSchema: map[string]any{"type": "object"},
				Placement:   string(ToolPlacementEnvironment),
				ExtensionID: "conversation-reader",
			},
		},
		Config: runnerpayload.EnvironmentConfig{
			ToolMode:            llmtypes.ToolModePatch,
			EnableFSSearchTools: true,
			SystemPromptPath:    "/runner/custom.tmpl",
			SystemPromptContent: "runner prompt {{.WorkingDirectory}}",
			SystemPromptArgs:    map[string]string{"scope": "runner"},
			SystemInformation: &llmtypes.SystemInformation{
				IsGitRepo: true,
				Platform:  "darwin",
				OSVersion: "macOS 26.0",
				Date:      "2026-08-09",
			},
		},
		Capabilities: runnerpayload.EnvironmentCapabilities{ToolUpdates: true, Commands: true},
	}

	environment := NewRemoteEnvironment(
		controller,
		"runner-1",
		WithRemoteRunIDGenerator(func() (string, error) {
			return "run-1", nil
		}),
	)
	manifest, err := environment.Open(t.Context(), RunSpec{
		ConversationID:           "conversation-1",
		Reload:                   true,
		EnvironmentProfile:       "runner-workspace",
		ExpectedWorkingDirectory: "/runner/other-project",
		Config: llmtypes.Config{
			Provider:         "openai",
			Model:            "gpt-test",
			Profile:          "workspace",
			RecipeName:       "initial",
			WorkingDirectory: " /runner/other-project ",
		},
		InvokedBy: "subagent",
	})
	require.NoError(t, err)
	assert.True(t, environment.IsOpen())
	assert.Equal(t, "runner-1", controller.openRunnerID)
	assert.Equal(t, "conversation-1", controller.openParams.ConversationID)
	assert.True(t, controller.openParams.Reload)
	assert.Equal(t, "/runner/other-project", controller.openParams.CWD)
	assert.Equal(t, "/runner/other-project", controller.openParams.ExpectedCWD)
	assert.Equal(t, "workspace", controller.openParams.Agent.Profile)
	assert.Equal(t, "runner-workspace", controller.openParams.Agent.EnvironmentProfile)
	assert.Equal(t, "subagent", controller.openParams.Agent.InvokedBy)
	assert.True(t, controller.openParams.EnvironmentReload)
	assert.Equal(t, []string{ReloadResourcesToolName}, controller.openParams.ReservedToolNames)
	assert.Len(t, manifest.Tools, len(controller.manifest.Tools))
	assert.Equal(t, contextContent, manifest.Contexts["/runner/workspace/AGENTS.md"])
	require.NotNil(t, manifest.Config)
	assert.Equal(t, "/runner/custom.tmpl", manifest.Config.SystemPromptPath)
	assert.Equal(t, "runner prompt {{.WorkingDirectory}}", manifest.Config.SystemPromptContent)
	require.NotNil(t, manifest.Config.SystemInformation)
	assert.True(t, manifest.Config.SystemInformation.IsGitRepo)
	assert.Equal(t, "darwin", manifest.Config.SystemInformation.Platform)
	assert.Equal(t, "macOS 26.0", manifest.Config.SystemInformation.OSVersion)
	assert.Equal(t, "2026-08-09", manifest.Config.SystemInformation.Date)

	fileDefinition, ok := manifest.ToolDefinition("file_read")
	require.True(t, ok)
	assert.Equal(t, ToolPlacementEnvironment, fileDefinition.Placement)
	conversationDefinition, ok := manifest.ToolDefinition("read_conversation")
	require.True(t, ok)
	assert.Equal(t, ToolPlacementEnvironment, conversationDefinition.Placement)
	assert.Equal(t, "Read a conversation using an extension", conversationDefinition.Description)

	command, err := environment.ExecuteCommand(t.Context(), CommandRequest{Message: "/review"})
	require.NoError(t, err)
	assert.Equal(t, CommandActionRunAgent, command.Action)
	assert.Equal(t, "review this", command.Prompt)
	assert.Equal(t, "Please review this", command.Display)
	assert.True(t, command.DisplayOverride)

	message, err := environment.ProcessUserMessage(t.Context(), "hello")
	require.NoError(t, err)
	assert.Equal(t, "modified: hello", message)
	initDecision, err := environment.ProcessAgentInit(t.Context(), "base", []string{"file_read", "read_conversation"})
	require.NoError(t, err)
	assert.Equal(t, "base\npatched", initDecision.SystemPrompt)
	assert.Equal(t, []string{"file_read"}, initDecision.AllowedTools)
	assert.True(t, initDecision.ToolsModified)

	callDecision, err := environment.DispatchToolCall(t.Context(), ToolRequest{Name: "file_read", Input: `{}`, ToolCallID: "tool-1"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"changed"}`, callDecision.Input)

	var updates []ToolUpdate
	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{
		Name:       "file_read",
		Input:      `{"path":"original"}`,
		ToolCallID: "tool-1",
	}, func(update ToolUpdate) {
		updates = append(updates, update)
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"effective"}`, execution.Input)
	assert.Equal(t, "complete", execution.Result.AssistantFacing())
	assert.True(t, execution.Modified)
	require.Len(t, updates, 1)
	assert.Equal(t, "partial", updates[0].Result.AssistantFacing())
	assert.True(t, updates[0].Modified)
	rich, ok := execution.Result.(tooltypes.MultiModalToolResult)
	require.True(t, ok)
	assert.Equal(t, "rich", rich.ContentParts()[0].Text)

	readerExecution, err := environment.ExecuteTool(t.Context(), ToolRequest{
		Name:       "read_conversation",
		Input:      `{"conversation_id":"saved","goal":"extract changes"}`,
		ToolCallID: "tool-reader",
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "file_read", controller.toolParams.Name, "denied tools must not reach the runner")
	assert.Equal(t, "blocked", readerExecution.FailureKind)
	assert.False(t, readerExecution.StructuredResult.Success)

	require.NoError(t, environment.CloseWithError(t.Context(), context.Canceled))
	assert.False(t, environment.IsOpen())
	assert.Equal(t, "run-1", controller.canceledRunID)
	assert.Equal(t, "run-1", controller.closedRunID)
	assert.Equal(t, protocol.RunStatusCanceled, controller.closedStatus)
	assert.Equal(t, llmtypes.NewAgentRunOutcome(context.Canceled, ""), controller.closedOutcome)
}

func TestRemoteEnvironmentCloseWithOutcome(t *testing.T) {
	controller := &fakeRemoteController{manifest: runnerpayload.Manifest{RunID: "run-1"}}
	environment := NewRemoteEnvironment(controller, "runner-1", WithRemoteRunIDGenerator(func() (string, error) {
		return "run-1", nil
	}))
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	cancel()
	outcome := llmtypes.AgentRunOutcome{Status: "succeeded", Reason: "turn_limit"}
	require.NoError(t, environment.CloseWithOutcome(ctx, outcome))
	assert.Equal(t, "run-1", controller.closedRunID)
	assert.Equal(t, outcome, controller.closedOutcome)
	require.NoError(t, controller.closeContext.Err(), "cleanup must outlive run cancellation")
	_, hasDeadline := controller.closeContext.Deadline()
	assert.False(t, hasDeadline, "runner-owned cleanup budgets must not race a caller deadline")
	assert.Empty(t, controller.canceledRunID)
	assert.False(t, environment.IsOpen())
	require.NoError(t, environment.CloseWithOutcome(t.Context(), llmtypes.NewAgentRunOutcome(context.Canceled, "")))
	assert.Equal(t, outcome, controller.closedOutcome, "repeated close must not replace the termination outcome")
}

func TestRemoteEnvironmentRejectsMismatchedContextDigest(t *testing.T) {
	controller := &fakeRemoteController{manifest: runnerpayload.Manifest{
		ProtocolVersion: protocol.Version,
		RunnerID:        "runner-1",
		RunID:           "run-1",
		Generation:      1,
		ContextFiles: []runnerpayload.ContextFile{{
			Path:    "AGENTS.md",
			Content: "changed",
			Digest:  "sha256:not-the-content",
		}},
	}}
	environment := NewRemoteEnvironment(controller, "runner-1", WithRemoteRunIDGenerator(func() (string, error) {
		return "run-1", nil
	}))
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.ErrorContains(t, err, "context digest")
	assert.Equal(t, protocol.RunStatusFailed, controller.closedStatus)
}

func TestRemoteEnvironmentSkipsOnlyKnownUnsubscribedTurnEnd(t *testing.T) {
	for _, test := range []struct {
		name       string
		subscribed *bool
		calls      int
	}{
		{name: "old runner", calls: 1},
		{name: "subscribed", subscribed: new(true), calls: 1},
		{name: "no subscribers", subscribed: new(false)},
	} {
		t.Run(test.name, func(t *testing.T) {
			controller := &fakeRemoteController{manifest: runnerpayload.Manifest{TurnEndSubscribed: test.subscribed}}
			environment := NewRemoteEnvironment(controller, "runner")
			_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
			require.NoError(t, err)
			_, err = environment.DispatchTurnEnd(t.Context(), "", 1)
			require.NoError(t, err)
			assert.Len(t, controller.calls, test.calls)
			if test.calls == 0 {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				_, err = environment.DispatchTurnEnd(ctx, "", 2)
				assert.ErrorIs(t, err, context.Canceled)
				assert.Empty(t, controller.calls)
			}
			require.NoError(t, environment.Close(t.Context()))
			_, err = environment.DispatchTurnEnd(t.Context(), "", 3)
			assert.ErrorContains(t, err, "not open")
		})
	}
}

func TestRemoteEnvironmentRefreshesTurnEndSubscriptionOnReload(t *testing.T) {
	controller := &reloadRemoteController{fakeRemoteController: fakeRemoteController{manifest: runnerpayload.Manifest{
		RunID: "run", WorkingDirectory: "/workspace", EnvironmentRevision: 1,
		TurnEndSubscribed: new(false), Capabilities: runnerpayload.EnvironmentCapabilities{EnvironmentReload: true},
	}}}
	environment := NewRemoteEnvironment(controller, "runner", WithRemoteRunIDGenerator(func() (string, error) { return "run", nil }))
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
	require.NoError(t, err)
	for _, subscribed := range []bool{true, false} {
		controller.reload = func(_ context.Context, params protocol.RunReloadParams) (runnerpayload.RunReloadResult, error) {
			fresh := controller.manifest
			fresh.EnvironmentRevision = params.ExpectedEnvironmentRevision + 1
			fresh.TurnEndSubscribed = new(subscribed)
			return runnerpayload.RunReloadResult{Manifest: fresh}, nil
		}
		_, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: ReloadResourcesToolName, Input: "{}"}, nil)
		require.NoError(t, err)
		outcome, err := environment.ReloadPendingResources(t.Context())
		require.NoError(t, err)
		require.True(t, outcome.Reloaded)
		controller.calls = nil
		_, err = environment.DispatchTurnEnd(t.Context(), "", 1)
		require.NoError(t, err)
		if subscribed {
			assert.Equal(t, []string{protocol.MethodLifecycleDispatch}, controller.calls)
		} else {
			assert.Empty(t, controller.calls)
		}
	}
	require.NoError(t, environment.Close(t.Context()))
}

func TestRemoteEnvironmentFollowUpWireCompatibility(t *testing.T) {
	largeLegacy := runnerpayload.LifecycleDispatchResult{}
	var largeExpected []extensions.FollowUpMessage
	for range 40 {
		text := strings.Repeat("legacy prompt ", 1024)
		largeLegacy.FollowUpMessages = append(largeLegacy.FollowUpMessages, text)
		largeExpected = append(largeExpected, extensions.FollowUpMessage{
			ExtensionID: "legacy-runner", FollowUp: extensions.FollowUp{Text: text, Visibility: "visible"},
		})
	}
	largeReply, err := json.Marshal(largeLegacy)
	require.NoError(t, err)
	emptyReply, err := json.Marshal(runnerpayload.LifecycleDispatchResult{FollowUps: []extensions.FollowUpMessage{}})
	require.NoError(t, err)
	for _, test := range []struct {
		name  string
		reply string
		want  []extensions.FollowUpMessage
	}{
		{
			name:  "old runner",
			reply: "{\"followUpMessages\":[\"legacy\"]}",
			want:  []extensions.FollowUpMessage{{ExtensionID: "legacy-runner", FollowUp: extensions.FollowUp{Text: "legacy", Visibility: "visible"}}},
		},
		{
			name:  "legacy prompts have no follow-up-specific size or count cap",
			reply: string(largeReply),
			want:  largeExpected,
		},
		{
			name:  "new runner with visible legacy projection",
			reply: "{\"followUps\":[{\"text\":\"visible\",\"visibility\":\"visible\",\"extensionId\":\"mailbox\",\"key\":\"inbox\",\"revision\":42},{\"text\":\"hidden\",\"visibility\":\"hidden\",\"extensionId\":\"mailbox\"}],\"followUpMessages\":[\"visible\"]}",
			want: []extensions.FollowUpMessage{
				{ExtensionID: "mailbox", FollowUp: extensions.FollowUp{Text: "visible", Visibility: "visible", Key: "inbox", Revision: 42}},
				{ExtensionID: "mailbox", FollowUp: extensions.FollowUp{Text: "hidden", Visibility: "hidden"}},
			},
		},
		{
			name:  "current runner omits empty structured decision",
			reply: string(emptyReply),
		},
		{
			// A decoder edge case, not output from the current Go runner's omitempty fields.
			name:  "explicit empty structured decision from another encoder wins",
			reply: "{\"followUps\":[],\"followUpMessages\":[\"stale\"]}",
			want:  []extensions.FollowUpMessage{},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			controller := &fakeRemoteController{
				manifest:       runnerpayload.Manifest{ProtocolVersion: protocol.Version, RunnerID: "runner-1", RunID: "run-1", Generation: 1, WorkingDirectory: "/workspace"},
				lifecycleReply: json.RawMessage(test.reply),
			}
			environment := NewRemoteEnvironment(controller, "runner-1", WithRemoteRunIDGenerator(func() (string, error) { return "run-1", nil }))
			_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation"})
			require.NoError(t, err)
			turn, err := environment.DispatchTurnEnd(t.Context(), "", 1)
			require.NoError(t, err)
			assert.Equal(t, test.want, turn)
			agent, err := environment.DispatchAgentEnd(t.Context(), nil)
			require.NoError(t, err)
			assert.Equal(t, test.want, agent)
		})
	}
}

func TestRemoteEnvironmentLifecycleHelpersAndToolProxy(t *testing.T) {
	content := "# Runner context"
	controller := &fakeRemoteController{manifest: runnerpayload.Manifest{
		ProtocolVersion:  protocol.Version,
		RunnerID:         "runner-1",
		RunID:            "run-1",
		Generation:       1,
		WorkingDirectory: "/runner/workspace",
		ContextFiles: []runnerpayload.ContextFile{{
			Path:    "/runner/workspace/AGENTS.md",
			Content: content,
			Digest:  remoteContentDigest(content),
		}},
		Tools: []runnerpayload.ToolDefinition{{
			Name:        "file_read",
			Description: "Read a file",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
		}},
		Capabilities: runnerpayload.EnvironmentCapabilities{ToolUpdates: true},
	}}
	environment := NewRemoteEnvironment(controller, "runner-1",
		WithRemoteClientCapabilities(protocol.ClientCapabilities{InteractiveUI: true, PersistentWidgets: true, PersistentSurfaces: true}),
		WithRemoteRunIDGenerator(func() (string, error) { return "run-1", nil }),
	)
	manifest, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.NoError(t, err)
	assert.Equal(t, "run-1", environment.RunID())
	assert.Equal(t, manifest.WorkingDirectory, environment.Manifest().WorkingDirectory)
	assert.True(t, controller.openParams.ClientCapabilities.InteractiveUI)
	assert.True(t, controller.openParams.ClientCapabilities.PersistentWidgets)
	assert.True(t, controller.openParams.ClientCapabilities.PersistentSurfaces)
	assert.True(t, environment.CanStreamToolUpdates())

	require.NoError(t, environment.DispatchAgentStart(t.Context()))
	require.NoError(t, environment.DispatchTurnStart(t.Context(), 2))
	turnFollowUps, err := environment.DispatchTurnEnd(t.Context(), "done", 3)
	require.NoError(t, err)
	followUps, err := environment.DispatchAgentEnd(t.Context(), []llmtypes.Message{{Role: "user", Content: "hello"}})
	require.NoError(t, err)
	assert.Equal(t, []extensions.FollowUpMessage{{FollowUp: extensions.FollowUp{Text: "follow up", Visibility: "hidden", Key: "mailbox", Revision: 42}, ExtensionID: "test"}}, followUps)
	assert.Equal(t, followUps, turnFollowUps)
	structured := tooltypes.StructuredToolResult{ToolName: "file_read", Success: true}
	update, err := environment.DispatchToolUpdate(t.Context(), ToolOutputRequest{Name: "file_read", Input: `{}`, ToolCallID: "tool-1", StructuredResult: structured})
	require.NoError(t, err)
	assert.True(t, update.Accepted)
	result, err := environment.DispatchToolResult(t.Context(), ToolOutputRequest{Name: "file_read", Input: `{}`, ToolCallID: "tool-1", StructuredResult: structured})
	require.NoError(t, err)
	assert.True(t, result.Accepted)

	definition, ok := environment.Manifest().ToolDefinition("file_read")
	require.True(t, ok)
	proxy, ok := definition.Tool.(*remoteToolProxy)
	require.True(t, ok)
	assert.Equal(t, "file_read", proxy.Name())
	assert.Equal(t, "Read a file", proxy.Description())
	assert.Equal(t, "object", proxy.RawInputSchema()["type"])
	assert.NotNil(t, proxy.GenerateSchema())
	require.NoError(t, proxy.ValidateInput(nil, `{}`))
	require.Error(t, proxy.ValidateInput(nil, `not-json`))
	proxyResult := proxy.Execute(t.Context(), nil, `{}`)
	assert.True(t, proxyResult.IsError())
	assert.Contains(t, proxyResult.GetError(), "RemoteEnvironment")
	tracing, err := proxy.TracingKVs(`{}`)
	require.NoError(t, err)
	assert.Nil(t, tracing)

	require.NoError(t, environment.Close(t.Context()))
	assert.Equal(t, protocol.RunStatusSucceeded, controller.closedStatus)
	assert.Empty(t, environment.RunID())
	assert.False(t, environment.IsOpen())
}

func TestRemoteEnvironmentValidationAndFailurePaths(t *testing.T) {
	var nilEnvironment *RemoteEnvironment
	assert.False(t, nilEnvironment.IsOpen())
	assert.Empty(t, nilEnvironment.Manifest())
	assert.Empty(t, nilEnvironment.RunID())
	assert.False(t, nilEnvironment.CanStreamToolUpdates())
	require.NoError(t, nilEnvironment.Close(t.Context()))
	_, _, err := nilEnvironment.activeRunSnapshot()
	require.ErrorContains(t, err, "required")

	_, err = NewRemoteEnvironment(nil, "runner-1").Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.ErrorContains(t, err, "controller")
	_, err = NewRemoteEnvironment(&fakeRemoteController{}, "").Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.ErrorContains(t, err, "runner id")
	_, err = NewRemoteEnvironment(&fakeRemoteController{}, "runner-1").Open(t.Context(), RunSpec{})
	require.ErrorContains(t, err, "conversation id")

	controller := &fakeRemoteController{}
	environment := NewRemoteEnvironment(controller, "runner-1", WithRemoteRunIDGenerator(func() (string, error) {
		return "", errors.New("id failed")
	}))
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.ErrorContains(t, err, "generate remote run id")
	assert.False(t, environment.IsOpen())

	controller.openErr = errors.New("offline")
	environment = NewRemoteEnvironment(controller, "runner-1", WithRemoteRunIDGenerator(func() (string, error) { return "run-1", nil }))
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.ErrorContains(t, err, "offline")

	validController := &fakeRemoteController{manifest: runnerpayload.Manifest{
		ProtocolVersion: protocol.Version,
		RunnerID:        "runner-1",
		RunID:           "run-1",
		Generation:      1,
	}}
	environment = NewRemoteEnvironment(validController, "runner-1", WithRemoteRunIDGenerator(func() (string, error) { return "run-1", nil }))
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.NoError(t, err)
	_, err = environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.ErrorContains(t, err, "already active")
	_, err = environment.DispatchToolCall(t.Context(), ToolRequest{Name: "tool", Input: "not-json"})
	require.ErrorContains(t, err, "valid JSON")
	_, err = environment.ExecuteTool(t.Context(), ToolRequest{Name: "tool", Input: "not-json"}, nil)
	require.ErrorContains(t, err, "valid JSON")
	validController.omitStructured = true
	_, err = environment.DispatchToolResult(t.Context(), ToolOutputRequest{Name: "tool", Input: `{}`, StructuredResult: tooltypes.StructuredToolResult{ToolName: "tool"}})
	require.ErrorContains(t, err, "omitted structured result")
	validController.closeErr = errors.New("close failed")
	err = environment.CloseWithError(t.Context(), errors.New("run failed"))
	require.ErrorContains(t, err, "close failed")
	assert.Equal(t, protocol.RunStatusFailed, validController.closedStatus)
	assert.False(t, environment.IsOpen())
}

func TestRemoteToolResultAccessors(t *testing.T) {
	structured := tooltypes.StructuredToolResult{ToolName: "tool", Success: false, Error: "structured error"}
	result := newRemoteToolResult(runnerpayload.ToolResult{
		AssistantFacing: "assistant",
		DisplayOutput:   "display",
		Error:           "wire error",
		Structured:      structured,
		ContentParts:    []tooltypes.ToolResultContentPart{{Type: tooltypes.ToolResultContentPartTypeText, Text: "part"}},
	})
	assert.Equal(t, "assistant", result.AssistantFacing())
	assert.Equal(t, "display", result.GetResult())
	assert.True(t, result.IsError())
	assert.Equal(t, "wire error", result.GetError())
	assert.Equal(t, structured, result.StructuredData())
	parts := result.ContentParts()
	require.Len(t, parts, 1)
	parts[0].Text = "changed"
	assert.Equal(t, "part", result.ContentParts()[0].Text)
}

func TestRemoteEnvironmentReturnsOversizedToolResultAsInBandError(t *testing.T) {
	controller := &fakeRemoteController{
		manifest: runnerpayload.Manifest{
			ProtocolVersion: protocol.Version,
			RunnerID:        "runner-1",
			RunID:           "run-1",
			Generation:      1,
		},
		executeErr: &protocol.RPCError{
			Code:    protocol.ErrorCodeUnavailable,
			Message: "runner rpc result exceeds the connection message-size limit; return a smaller result",
			Data:    protocol.RPCErrorData{Reason: protocol.ErrorReasonResultTooLarge},
		},
	}
	environment := NewRemoteEnvironment(controller, "runner-1", WithRemoteRunIDGenerator(func() (string, error) { return "run-1", nil }))
	_, err := environment.Open(t.Context(), RunSpec{ConversationID: "conversation-1"})
	require.NoError(t, err)

	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{
		Name:       "file_read",
		Input:      `{"path":"large.log"}`,
		ToolCallID: "tool-1",
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, execution.Result)
	assert.True(t, execution.Result.IsError())
	assert.Contains(t, execution.Result.GetError(), "smaller result")
	assert.False(t, execution.StructuredResult.Success)
	assert.Equal(t, "file_read", execution.StructuredResult.ToolName)
	assert.JSONEq(t, `{"path":"large.log"}`, execution.Input)
}

func TestConvertRemoteManifestRejectsInvalidContextPaths(t *testing.T) {
	environment := NewRemoteEnvironment(&fakeRemoteController{}, "runner-1")
	_, err := environment.convertManifest(runnerpayload.Manifest{ContextFiles: []runnerpayload.ContextFile{{Content: "missing path", Digest: remoteContentDigest("missing path")}}}, llmtypes.Config{})
	require.ErrorContains(t, err, "without a path")

	content := "same"
	_, err = environment.convertManifest(runnerpayload.Manifest{ContextFiles: []runnerpayload.ContextFile{
		{Path: "AGENTS.md", Content: content, Digest: remoteContentDigest(content)},
		{Path: "AGENTS.md", Content: content, Digest: remoteContentDigest(content)},
	}}, llmtypes.Config{})
	require.ErrorContains(t, err, "duplicate context path")
}
