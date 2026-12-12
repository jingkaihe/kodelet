package base

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/invopop/jsonschema"
	"github.com/jingkaihe/kodelet/pkg/agentenv"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/telemetry/telemetrytest"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/jingkaihe/kodelet/pkg/tools/renderers"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
)

type multimodalTool struct{}

func TestEnvironmentToolTraceIncludesRemoteLifecycle(t *testing.T) {
	for _, capture := range []bool{false, true} {
		for _, failed := range []bool{false, true} {
			t.Run("capture="+strconv.FormatBool(capture)+"/failed="+strconv.FormatBool(failed), func(t *testing.T) {
				recorder, provider := telemetrytest.NewRecorder(t, capture)
				ctx, invocation := provider.Tracer("test").Start(t.Context(), "invocation")
				var toolContext trace.SpanContext
				environment := &recordingAgentEnvironment{
					open: true,
					executeTool: func(ctx context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
						toolContext = trace.SpanContextFromContext(ctx)
						_, remote := provider.Tracer("test").Start(ctx, "rpc tool.execute")
						defer remote.End()
						if failed {
							return agentenv.ToolExecution{}, assert.AnError
						}
						return agentenv.ToolExecution{Input: request.Input, Result: tooltypes.BaseToolResult{Result: "private output"}}, nil
					},
				}
				thread := &environmentThreadStub{threadStub: &threadStub{}, environment: environment}
				out := ExecuteEnvironmentTool(ctx, thread, renderers.NewRendererRegistry(), "bash", `{"command":"private input"}`, "call-1")
				invocation.End()
				if failed {
					assert.ErrorIs(t, out.Err, assert.AnError)
				} else {
					require.NoError(t, out.Err)
				}
				spans := recorder.Ended()
				require.Len(t, spans, 3)
				tool := spans[1]
				assert.Equal(t, "execute_tool bash", tool.Name())
				assert.Equal(t, invocation.SpanContext().SpanID(), tool.Parent().SpanID())
				assert.Equal(t, invocation.SpanContext().TraceID(), tool.SpanContext().TraceID())
				assert.Equal(t, toolContext, tool.SpanContext())
				assert.Equal(t, toolContext.SpanID(), spans[0].Parent().SpanID())
				assert.Contains(t, tool.Attributes(), attribute.String("gen_ai.tool.call.id", "call-1"))
				assert.Equal(t, failed, tool.Status().Code == codes.Error)
				arguments := attribute.String("gen_ai.tool.call.arguments", `{"command":"private input"}`)
				if capture {
					assert.Contains(t, tool.Attributes(), arguments)
					if !failed {
						assert.Contains(t, tool.Attributes(), attribute.String("gen_ai.tool.call.result", out.Result.AssistantFacing()))
					}
				} else {
					assert.NotContains(t, tool.Attributes(), arguments)
					for _, attr := range tool.Attributes() {
						assert.NotEqual(t, attribute.Key("gen_ai.tool.call.result"), attr.Key)
					}
				}
			})
		}
	}
}

func (t multimodalTool) GenerateSchema() *jsonschema.Schema { return &jsonschema.Schema{} }
func (t multimodalTool) Name() string                       { return "view_image" }
func (t multimodalTool) Description() string                { return "test multimodal tool" }
func (t multimodalTool) ValidateInput(tooltypes.State, string) error {
	return nil
}

func (t multimodalTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return multimodalToolResult{BaseToolResult: tooltypes.BaseToolResult{Result: "image available"}}
}
func (t multimodalTool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

type multimodalToolResult struct {
	tooltypes.BaseToolResult
}

type lateUpdateTool struct {
	callback tooltypes.ToolUpdateCallback
}

func (t *lateUpdateTool) GenerateSchema() *jsonschema.Schema { return &jsonschema.Schema{} }
func (t *lateUpdateTool) Name() string                       { return "late_update" }
func (t *lateUpdateTool) Description() string                { return "test streaming updates" }
func (t *lateUpdateTool) ValidateInput(tooltypes.State, string) error {
	return nil
}

func (t *lateUpdateTool) Execute(context.Context, tooltypes.State, string) tooltypes.ToolResult {
	return tooltypes.BaseToolResult{Result: "complete"}
}

func (t *lateUpdateTool) ExecuteStreaming(
	_ context.Context,
	_ tooltypes.State,
	_ string,
	onUpdate tooltypes.ToolUpdateCallback,
) tooltypes.ToolResult {
	t.callback = onUpdate
	onUpdate(tooltypes.BaseToolResult{Result: "running"})
	return tooltypes.BaseToolResult{Result: "complete"}
}
func (t *lateUpdateTool) TracingKVs(string) ([]attribute.KeyValue, error) { return nil, nil }

type toolUpdateHandler struct {
	updates []string
}

type environmentThreadStub struct {
	*threadStub
	environment agentenv.Environment
}

func (t *environmentThreadStub) GetEnvironment() agentenv.Environment {
	return t.environment
}

func (t *environmentThreadStub) SetEnvironment(environment agentenv.Environment) {
	t.environment = environment
}

func (t *environmentThreadStub) SetEnvironmentState(state tooltypes.State) {
	t.state = state
}

func (t *environmentThreadStub) ApplyEnvironmentConfig(config agentenv.EnvironmentConfig) {
	t.config.WorkingDirectory = t.environment.Manifest().WorkingDirectory
	t.config.ToolMode = config.ToolMode
	t.config.CodeMode = config.CodeMode
	t.config.EnableFSSearchTools = config.EnableFSSearchTools
	t.config.Sysprompt = config.SystemPromptPath
	t.config.SyspromptContent = config.SystemPromptContent
	t.config.SyspromptInline = config.SystemPromptPath != "" || config.SystemPromptContent != ""
	t.config.SyspromptArgs = config.SystemPromptArgs
	t.config.SystemInformation = config.SystemInformation.Clone()
}

type projectedEnvironment struct {
	agentenv.Environment
	manifest agentenv.Manifest
	opened   bool
	spec     agentenv.RunSpec
}

func (e *projectedEnvironment) Open(_ context.Context, spec agentenv.RunSpec) (agentenv.Manifest, error) {
	e.opened = true
	e.spec = spec.Clone()
	return e.manifest.Clone(), nil
}

func (e *projectedEnvironment) IsOpen() bool                { return e.opened }
func (e *projectedEnvironment) Manifest() agentenv.Manifest { return e.manifest.Clone() }
func (e *projectedEnvironment) Close(context.Context) error {
	e.opened = false
	return nil
}

func (h *toolUpdateHandler) HandleText(string)                                     {}
func (h *toolUpdateHandler) HandleToolUse(string, string, string)                  {}
func (h *toolUpdateHandler) HandleToolResult(string, string, tooltypes.ToolResult) {}
func (h *toolUpdateHandler) HandleThinking(string)                                 {}
func (h *toolUpdateHandler) HandleDone()                                           {}
func (h *toolUpdateHandler) HandleToolUpdate(_, _ string, result tooltypes.ToolResult) {
	h.updates = append(h.updates, result.GetResult())
}

func (r multimodalToolResult) StructuredData() tooltypes.StructuredToolResult {
	return tooltypes.StructuredToolResult{
		ToolName:  "view_image",
		Success:   true,
		Timestamp: time.Now(),
	}
}

func (r multimodalToolResult) ContentParts() []tooltypes.ToolResultContentPart {
	return []tooltypes.ToolResultContentPart{{
		Type:     tooltypes.ToolResultContentPartTypeImage,
		ImageURL: "data:image/png;base64,ZmFrZQ==",
		MimeType: "image/png",
	}}
}

func TestNewThreadInitializesRendererRegistry(t *testing.T) {
	bt := NewThread(llmtypes.Config{}, "conv-id")
	require.NotNil(t, bt.RendererRegistry)
}

func TestExecuteToolPanicsWithNilRendererRegistry(t *testing.T) {
	assert.PanicsWithValue(t, "rendererRegistry must not be nil", func() {
		ExecuteTool(
			context.Background(),
			nil,
			&mockState{},
			nil,
			"unknown_tool",
			"{}",
			"call-id",
		)
	})
}

func TestExecuteToolWithInjectedRendererRegistry(t *testing.T) {
	execution := ExecuteTool(
		context.Background(),
		nil,
		&mockState{},
		renderers.NewRendererRegistry(),
		"unknown_tool",
		"{}",
		"call-id",
	)

	assert.NotNil(t, execution.Result)
	assert.NotEmpty(t, execution.RenderedOutput)
}

func TestExecuteToolPreservesMultimodalResultWhenExtensionRuntimeIsIdle(t *testing.T) {
	state := &toolState{tools: []tooltypes.Tool{multimodalTool{}}}
	thread := &threadStub{
		config:         llmtypes.Config{Extensions: extensions.EmptyRuntime()},
		conversationID: "conv-id",
		state:          state,
	}

	execution := ExecuteTool(
		context.Background(),
		thread,
		state,
		renderers.NewRendererRegistry(),
		"view_image",
		"{}",
		"call-id",
	)

	multimodalResult, ok := execution.Result.(tooltypes.MultiModalToolResult)
	require.True(t, ok)
	assert.Equal(t, []tooltypes.ToolResultContentPart{{
		Type:     tooltypes.ToolResultContentPartTypeImage,
		ImageURL: "data:image/png;base64,ZmFrZQ==",
		MimeType: "image/png",
	}}, multimodalResult.ContentParts())
}

func TestExecuteToolWithHandlerForwardsUpdatesAndRejectsLateCallbacks(t *testing.T) {
	tool := &lateUpdateTool{}
	state := &toolState{tools: []tooltypes.Tool{tool}}
	handler := &toolUpdateHandler{}

	execution := ExecuteToolWithHandler(
		context.Background(),
		nil,
		state,
		renderers.NewRendererRegistry(),
		tool.Name(),
		`{}`,
		"call-id",
		handler,
	)

	assert.Equal(t, "complete", execution.Result.GetResult())
	assert.Equal(t, []string{"running"}, handler.updates)
	require.NotNil(t, tool.callback)

	tool.callback(tooltypes.BaseToolResult{Result: "too late"})
	assert.Equal(t, []string{"running"}, handler.updates)
}

func TestExecuteEnvironmentToolAllowsExtensionConversationReader(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	environment := agentenv.NewLocalEnvironment(t.TempDir(), nil, namedTool("read_conversation"))
	thread := &environmentThreadStub{
		threadStub: &threadStub{
			conversationID: "conv-extension-tool",
		},
		environment: environment,
	}

	manifest, err := OpenEnvironment(t.Context(), thread)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, CloseEnvironment(t.Context(), thread)) })
	definition, ok := manifest.ToolDefinition("read_conversation")
	require.True(t, ok)
	assert.Equal(t, agentenv.ToolPlacementEnvironment, definition.Placement)
	assert.Equal(t, "test tool", definition.Description)

	execution := ExecuteEnvironmentTool(
		t.Context(),
		thread,
		renderers.NewRendererRegistry(),
		"read_conversation",
		`{"conversation_id":"saved-conversation","goal":"extract phase one"}`,
		"call-conversation",
	)

	require.NoError(t, execution.Err)
	require.NotNil(t, execution.Result)
	assert.False(t, execution.Result.IsError())
	assert.Equal(t, "ok", execution.Result.GetResult())
}

func TestOpenEnvironmentAppliesPinnedRunnerConfiguration(t *testing.T) {
	environment := &projectedEnvironment{manifest: agentenv.Manifest{
		WorkingDirectory: "/runner/workspace",
		Config: &agentenv.EnvironmentConfig{
			ToolMode:            llmtypes.ToolModePatch,
			CodeMode:            "only",
			EnableFSSearchTools: true,
			SystemPromptPath:    "/runner/custom.tmpl",
			SystemPromptContent: "runner prompt",
			SystemPromptArgs:    map[string]string{"project": "kodelet"},
			SystemInformation: &llmtypes.SystemInformation{
				IsGitRepo: true,
				Platform:  "darwin",
				OSVersion: "macOS 26.0",
				Date:      "2026-08-09",
			},
		},
	}}
	thread := &environmentThreadStub{
		threadStub:  &threadStub{config: llmtypes.Config{Provider: "openai"}},
		environment: environment,
	}

	_, err := OpenEnvironment(t.Context(), thread)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, CloseEnvironment(t.Context(), thread)) })
	config := thread.GetConfig()
	assert.Equal(t, "/runner/workspace", config.WorkingDirectory)
	assert.Equal(t, llmtypes.ToolModePatch, config.ToolMode)
	assert.Equal(t, "only", config.CodeMode)
	assert.True(t, config.EnableFSSearchTools)
	assert.Equal(t, "/runner/custom.tmpl", config.Sysprompt)
	assert.Equal(t, "runner prompt", config.SyspromptContent)
	assert.True(t, config.SyspromptInline)
	assert.Equal(t, map[string]string{"project": "kodelet"}, config.SyspromptArgs)
	require.NotNil(t, config.SystemInformation)
	assert.True(t, config.SystemInformation.IsGitRepo)
	assert.Equal(t, "darwin", config.SystemInformation.Platform)
	assert.Equal(t, "macOS 26.0", config.SystemInformation.OSVersion)
	assert.Equal(t, "2026-08-09", config.SystemInformation.Date)
}

func TestForkInitiatorBecomesExtensionInvokedBy(t *testing.T) {
	initiator := convtypes.ConversationForkInitiator{
		Type:        convtypes.ConversationForkInitiatorTypeExtensionTool,
		ExtensionID: "subagent-extension",
		ToolName:    "subagent",
	}
	child := convtypes.ForkConversationRecordWithOptions(
		convtypes.NewConversationRecord("parent"),
		convtypes.ConversationForkOptions{
			Mode:      convtypes.ConversationForkModeLiveSnapshot,
			Initiator: &initiator,
		},
	)
	environment := &projectedEnvironment{}
	thread := &environmentThreadStub{
		threadStub: &threadStub{
			conversationID: child.ID,
			metadata:       child.Metadata,
		},
		environment: environment,
	}

	_, err := OpenEnvironment(t.Context(), thread)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, CloseEnvironment(t.Context(), thread)) })

	assert.Equal(t, "subagent", environment.spec.InvokedBy)
	assert.Equal(t, "subagent", buildExtensionCallContext(thread, nil).InvokedBy)
}

func TestAgentInitPermissionsGateDirectCallsAndReset(t *testing.T) {
	var calls []string
	environment := &recordingAgentEnvironment{
		open: true,
		manifest: agentenv.Manifest{Tools: []agentenv.ToolDefinition{
			{Name: "code_execute", Tool: namedTool("code_execute")},
			{Name: "clock_now", Tool: namedTool("clock_now")},
			{Name: "clock_sleep", Tool: namedTool("clock_sleep")},
		}},
		executeTool: func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
			calls = append(calls, request.Name)
			return agentenv.ToolExecution{Result: tooltypes.BaseToolResult{Result: "ok"}}, nil
		},
	}
	thread := &environmentThreadStub{
		threadStub:  &threadStub{config: llmtypes.Config{CodeMode: "only"}},
		environment: environment,
	}
	call := func(name string) ToolExecution {
		return ExecuteEnvironmentTool(t.Context(), thread, renderers.NewRendererRegistry(), name, `{}`, "call")
	}
	environment.agentInitDecision = agentenv.AgentInitDecision{
		ToolsModified: true, AllowedTools: []string{"code_execute", "clock_now"},
	}
	decision, err := ProcessAgentInit(t.Context(), thread, "prompt")
	require.NoError(t, err)
	decision.AllowedTools[1] = "clock_sleep" // The returned list must not alias the active permissions.
	assert.Equal(t, []string{"code_execute"}, toolNames(AvailableEnvironmentToolsForThread(thread, false)))
	assert.False(t, call("clock_now").Result.IsError(), "hiding a schema is not a denial")
	blocked := call("clock_sleep")
	require.NoError(t, blocked.Err)
	assert.IsType(t, tooltypes.BlockedToolResult{}, blocked.Result)
	assert.Equal(t, "clock_sleep", blocked.StructuredResult.ToolName)
	assert.Equal(t, tooltypes.OutcomeBlockedByExtension, blocked.StructuredResult.Outcome)

	// Older runners omit allowedTools when the last tool is disabled.
	environment.agentInitDecision = agentenv.AgentInitDecision{ToolsModified: true}
	_, err = ProcessAgentInit(t.Context(), thread, "prompt")
	require.NoError(t, err)
	assert.Empty(t, AvailableEnvironmentToolsForThread(thread, false))
	assert.False(t, ToolAllowedForThread(thread, "openai_web_search"))
	assert.True(t, call("clock_now").Result.IsError())
	assert.True(t, call("code_execute").Result.IsError())
	assert.Equal(t, []string{"clock_now"}, calls)

	environment.agentInitDecision = agentenv.AgentInitDecision{}
	_, err = ProcessAgentInit(t.Context(), thread, "prompt")
	require.NoError(t, err)
	assert.False(t, call("clock_sleep").Result.IsError())
	assert.Equal(t, []string{"clock_now", "clock_sleep"}, calls)
}

func TestAgentInitPermissionsGateInProcessCalls(t *testing.T) {
	tool := &lateUpdateTool{}
	state := &toolState{tools: []tooltypes.Tool{tool}}
	thread := &threadStub{state: state}
	handler := &toolUpdateHandler{}
	registry := renderers.NewRendererRegistry()
	for _, allowed := range []any{[]string{"other"}, []any{}} {
		thread.SetMetadataValue(extensionAllowedToolsMetadataKey, allowed)
		direct := ExecuteToolWithHandler(t.Context(), thread, state, registry, tool.Name(), `{}`, "direct", handler)
		fallback := ExecuteEnvironmentToolWithHandler(t.Context(), thread, registry, tool.Name(), `{}`, "fallback", handler)
		for _, out := range []ToolExecution{direct, fallback} {
			require.NoError(t, out.Err)
			assert.IsType(t, tooltypes.BlockedToolResult{}, out.Result)
			assert.Contains(t, out.StructuredResult.Error, "not allowed")
		}
	}
	thread.config.ExecutionOptions = &llmtypes.ExecutionOptions{AllowedTools: new([]string{})}
	thread.SetMetadataValue(extensionAllowedToolsMetadataKey, []string{tool.Name()})
	assert.Empty(t, AvailableToolsForThread(thread, state, false))
	out := ExecuteToolWithHandler(t.Context(), thread, state, registry, tool.Name(), `{}`, "direct", handler)
	assert.True(t, out.Result.IsError(), "a patch cannot grant a tool denied by the request")
	assert.Equal(t, tooltypes.OutcomeBlocked, out.StructuredResult.Outcome)
	assert.NotContains(t, out.Result.AssistantFacing(), "extension")
	assert.Empty(t, handler.updates)
	assert.Nil(t, tool.callback)
}

func TestToolDenialRequiresActiveRecipeRestriction(t *testing.T) {
	thread := &threadStub{config: llmtypes.Config{RecipeName: "saved", AllowedTools: []string{"bash"}}}
	assert.Equal(t, tooltypes.OutcomeBlocked, toolDenialForThread(thread, "file_read"))
	thread.config.RecipeToolRestriction = true
	thread.SetMetadataValue(extensionAllowedToolsMetadataKey, []string{"bash"})
	assert.Equal(t, tooltypes.OutcomeBlockedByRecipe, toolDenialForThread(thread, "file_read"))
	thread.config.ExecutionOptions = &llmtypes.ExecutionOptions{AllowedTools: new([]string{"bash"})}
	assert.Equal(t, tooltypes.OutcomeBlocked, toolDenialForThread(thread, "file_read"))
}

func TestAgentInitPermissionsPreserveLegacyFilesystemSearch(t *testing.T) {
	for _, name := range []string{"grep_tool", "glob_tool"} {
		state := &toolState{tools: []tooltypes.Tool{namedTool(name)}}
		thread := &threadStub{state: state, config: llmtypes.Config{
			AllowedTools: []string{"file_read"}, EnableFSSearchTools: true,
		}}
		call := func() bool {
			out := ExecuteTool(t.Context(), thread, state, renderers.NewRendererRegistry(), name, `{}`, "search")
			return !out.Result.IsError()
		}
		assert.True(t, call(), "legacy search tools are additive")
		assert.Equal(t, []string{name}, toolNames(AvailableToolsForThread(thread, state, false)))
		thread.SetMetadataValue(extensionAllowedToolsMetadataKey, []string{"file_read"})
		assert.False(t, call(), "turn restrictions still apply")
		thread.SetMetadataValue(extensionAllowedToolsMetadataKey, []string{name})
		thread.config.ExecutionOptions = &llmtypes.ExecutionOptions{EnableFSSearchTools: new(false)}
		assert.False(t, call(), "explicit search disable wins")
		thread.config.ExecutionOptions = &llmtypes.ExecutionOptions{AllowedTools: new([]string{name})}
		assert.False(t, call(), "explicit selection intersects the legacy ceiling")
		assert.Empty(t, AvailableToolsForThread(thread, state, false))
	}
}

func TestCodeExecutionSnapshotsEffectiveCallableSet(t *testing.T) {
	for _, test := range []struct {
		name    string
		allowed []string
		want    []string
		blocked bool
	}{
		{name: "no extension restriction", want: []string{"bash", "search_issues"}},
		{name: "agent init narrows catalog", allowed: []string{"code_execute", "search_issues"}, want: []string{"search_issues"}},
		{name: "empty callable set remains explicit", allowed: []string{"code_execute"}, want: []string{}},
		{name: "empty agent init denies parent", allowed: []string{}, blocked: true},
		{
			name:    "model-only tools are never callable",
			allowed: []string{"code_execute", "skill", "search_issues"},
			want:    []string{"search_issues"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			dispatched := false
			environment := &recordingAgentEnvironment{
				open: true,
				manifest: agentenv.Manifest{Tools: []agentenv.ToolDefinition{
					{Name: "bash"},
					{Name: "code_execute"},
					{Name: "search_issues", Group: "mcp/test"},
					{Name: "host_forbidden"},
					{Name: "skill", ModelOnly: true},
				}},
				executeTool: func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
					dispatched = true
					require.NotNil(t, request.CallableTools)
					assert.Equal(t, test.want, *request.CallableTools)
					return agentenv.ToolExecution{Result: tooltypes.BaseToolResult{Result: "ok"}}, nil
				},
			}
			thread := &environmentThreadStub{
				environment: environment,
				threadStub: &threadStub{config: llmtypes.Config{
					CodeMode: "only", AllowedTools: []string{"code_execute", "bash", "search_issues", "skill"},
				}},
			}
			if test.allowed != nil {
				thread.SetMetadataValue(extensionAllowedToolsMetadataKey, test.allowed)
			}
			out := ExecuteEnvironmentTool(t.Context(), thread, renderers.NewRendererRegistry(), "code_execute", `{"code":"return await catalog.list()"}`, "parent")
			require.NoError(t, out.Err)
			assert.Equal(t, !test.blocked, dispatched)
			assert.Equal(t, test.blocked, out.Result.IsError())
		})
	}
}

func TestReloadResourcesHonorsHostAndTurnToolPolicy(t *testing.T) {
	for _, test := range []struct {
		name    string
		host    []string
		turn    []string
		blocked bool
	}{
		{name: "allowed"},
		{name: "host restriction", host: []string{"bash"}, blocked: true},
		{name: "agent init restriction", turn: []string{}, blocked: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dispatched := false
			thread := &environmentThreadStub{
				threadStub: &threadStub{config: llmtypes.Config{AllowedTools: test.host}},
				environment: &recordingAgentEnvironment{
					open: true,
					executeTool: func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
						dispatched = true
						return agentenv.ToolExecution{Result: tooltypes.BaseToolResult{Result: "requested"}}, nil
					},
				},
			}
			thread.SetMetadataValue(extensionAllowedToolsMetadataKey, test.turn)
			result := ExecuteEnvironmentTool(t.Context(), thread, renderers.NewRendererRegistry(), "reload_resources", `{}`, "reload")
			require.NoError(t, result.Err)
			assert.Equal(t, test.blocked, result.Result.IsError())
			assert.Equal(t, !test.blocked, dispatched)
		})
	}
}

func TestExecuteEnvironmentToolForwardsUpdatesAndNormalizesResults(t *testing.T) {
	var lateUpdate agentenv.ToolUpdateSink
	environment := &recordingAgentEnvironment{
		open: true,
		manifest: agentenv.Manifest{
			WorkingDirectory: "/runner/workspace",
			Tools: []agentenv.ToolDefinition{{
				Name:      "remote_tool",
				Placement: agentenv.ToolPlacementEnvironment,
			}},
		},
		executeTool: func(_ context.Context, request agentenv.ToolRequest, updates agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
			assert.Equal(t, "remote_tool", request.Name)
			assert.Equal(t, "call-remote", request.ToolCallID)
			lateUpdate = updates
			updates(agentenv.ToolUpdate{})
			updates(agentenv.ToolUpdate{Result: tooltypes.BaseToolResult{Result: "running"}})
			updates(agentenv.ToolUpdate{
				Result:           tooltypes.BaseToolResult{Result: "replaced"},
				StructuredResult: tooltypes.StructuredToolResult{ToolName: "remote_tool", Success: true},
				Modified:         true,
			})
			return agentenv.ToolExecution{
				Input:            `{"path":"normalized"}`,
				Result:           tooltypes.BaseToolResult{Result: "complete"},
				StructuredResult: tooltypes.StructuredToolResult{ToolName: "remote_tool", Success: true},
			}, nil
		},
	}
	thread := &environmentThreadStub{
		threadStub: &threadStub{
			config:         llmtypes.Config{RecipeName: "recipe"},
			conversationID: "conversation-remote",
			metadata:       map[string]any{"recipe_name": "metadata-recipe"},
		},
		environment: environment,
	}
	handler := &toolUpdateHandler{}

	execution := ExecuteEnvironmentToolWithHandler(
		t.Context(),
		thread,
		renderers.NewRendererRegistry(),
		"remote_tool",
		`{"path":"original"}`,
		"call-remote",
		handler,
	)

	require.NoError(t, execution.Err)
	assert.Equal(t, `{"path":"normalized"}`, execution.Input)
	assert.Equal(t, "complete", execution.Result.GetResult())
	assert.Equal(t, "remote_tool", execution.StructuredResult.ToolName)
	assert.NotEmpty(t, execution.RenderedOutput)
	require.Len(t, handler.updates, 2)
	assert.Equal(t, "running", handler.updates[0])
	require.NotNil(t, lateUpdate)
	lateUpdate(agentenv.ToolUpdate{Result: tooltypes.BaseToolResult{Result: "too late"}})
	assert.Len(t, handler.updates, 2)
}

func TestExecuteEnvironmentToolHandlesFailedAndMissingRunnerResults(t *testing.T) {
	environment := &recordingAgentEnvironment{
		open:     true,
		manifest: agentenv.Manifest{WorkingDirectory: "/runner/workspace"},
	}
	thread := &environmentThreadStub{threadStub: &threadStub{}, environment: environment}
	registry := renderers.NewRendererRegistry()

	sentinel := errors.New("runner link closed")
	environment.manifest.Tools = []agentenv.ToolDefinition{{Name: "remote", Placement: agentenv.ToolPlacementEnvironment}}
	environment.executeTool = func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		return agentenv.ToolExecution{}, sentinel
	}
	failed := ExecuteEnvironmentTool(t.Context(), thread, registry, "remote", `{}`, "call-remote")
	require.ErrorIs(t, failed.Err, sentinel)
	assert.Equal(t, `{}`, failed.Input)

	environment.executeTool = func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
		return agentenv.ToolExecution{Input: request.Input}, nil
	}
	missing := ExecuteEnvironmentTool(t.Context(), thread, registry, "remote", `{}`, "call-missing")
	require.NotNil(t, missing.Result)
	assert.True(t, missing.Result.IsError())
	assert.Contains(t, missing.Result.GetError(), "returned no tool result")
}

func TestExecuteEnvironmentToolHonorsResultMutation(t *testing.T) {
	mutated := tooltypes.StructuredToolResult{ToolName: "remote_tool", Success: false, Error: "redacted by runner policy"}
	environment := &recordingAgentEnvironment{
		open: true,
		manifest: agentenv.Manifest{
			WorkingDirectory: "/runner/workspace",
			Tools: []agentenv.ToolDefinition{{
				Name:      "remote_tool",
				Placement: agentenv.ToolPlacementEnvironment,
			}},
		},
		executeTool: func(_ context.Context, request agentenv.ToolRequest, _ agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
			return agentenv.ToolExecution{
				Input:            `{"changed":true}`,
				Result:           tooltypes.NewBlockedToolResult(request.Name, "policy denied"),
				StructuredResult: mutated,
				Modified:         true,
			}, nil
		},
	}
	thread := &environmentThreadStub{threadStub: &threadStub{conversationID: "conversation"}, environment: environment}

	execution := ExecuteEnvironmentTool(t.Context(), thread, renderers.NewRendererRegistry(), "remote_tool", `{}`, "call-remote")

	require.NoError(t, execution.Err)
	assert.Equal(t, `{"changed":true}`, execution.Input)
	assert.True(t, execution.Result.IsError())
	assert.Equal(t, "redacted by runner policy", execution.Result.GetError())
	assert.Equal(t, mutated, execution.StructuredResult)
}

func TestExecuteEnvironmentToolRebuildsModifiedCodeExecutionMedia(t *testing.T) {
	effective := tooltypes.StructuredToolResult{
		ToolName: "code_execute",
		Success:  true,
		Metadata: tooltypes.CodeExecutionMetadata{
			Status: "completed",
			Items: []tooltypes.CodeExecutionOutput{
				{Type: "json", Value: json.RawMessage(`"kept"`)},
				{Type: "image", ArtifactID: "art_kept"},
			},
		},
		Attachments: []tooltypes.ToolAttachment{{Type: "image", ArtifactID: "art_kept", MimeType: "image/png"}},
	}
	environment := &recordingAgentEnvironment{
		open:     true,
		manifest: agentenv.Manifest{Tools: []agentenv.ToolDefinition{{Name: "code_execute"}}},
		executeTool: func(context.Context, agentenv.ToolRequest, agentenv.ToolUpdateSink) (agentenv.ToolExecution, error) {
			return agentenv.ToolExecution{
				Result:           tooltypes.BaseToolResult{Result: "pre-hook output"},
				StructuredResult: effective,
				Modified:         true,
			}, nil
		},
	}
	thread := &environmentThreadStub{
		environment: environment,
		threadStub:  &threadStub{config: llmtypes.Config{CodeMode: "on"}},
	}

	out := ExecuteEnvironmentTool(t.Context(), thread, renderers.NewRendererRegistry(), "code_execute", `{"code":"return 1"}`, "parent")

	require.NoError(t, out.Err)
	assert.NotContains(t, out.Result.AssistantFacing(), "pre-hook output")
	rich, ok := out.Result.(tooltypes.MultiModalToolResult)
	require.True(t, ok)
	parts := rich.ContentParts()
	require.Len(t, parts, 4, "hook-modified code results keep their selected image")
	assert.Equal(t, "kept", parts[1].Text)
	assert.Equal(t, tooltypes.ToolResultContentPart{
		Type:       tooltypes.ToolResultContentPartTypeImage,
		ArtifactID: "art_kept",
		MimeType:   "image/png",
	}, parts[3])
}

func TestStructuredResultAdapter(t *testing.T) {
	result := StructuredResultToolResult{
		Result: tooltypes.StructuredToolResult{ToolName: "remote", Success: false, Error: "failed"},
	}
	assert.True(t, result.IsError())
	assert.Equal(t, "failed", result.GetError())
	assert.NotEmpty(t, result.GetResult())
	assert.Contains(t, result.AssistantFacing(), "failed")
	assert.Equal(t, result.Result, result.StructuredData())
	require.Len(t, result.ContentParts(), 1)
	assert.Equal(t, result.GetResult(), result.ContentParts()[0].Text)
	assert.Equal(t, result.GetResult(), result.String())
}
