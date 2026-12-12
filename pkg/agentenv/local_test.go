package agentenv

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalEnvironmentEndHooksReportCancellationWithoutRuntime(t *testing.T) {
	environment := NewLocalEnvironment(t.TempDir(), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	turn, err := environment.DispatchTurnEnd(ctx, "", 1)
	assert.Empty(t, turn)
	assert.ErrorIs(t, err, context.Canceled)
	agent, err := environment.DispatchAgentEnd(ctx, nil)
	assert.Empty(t, agent)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestLocalEnvironmentAdditionalToolsRespectPolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, test := range []struct {
		name    string
		config  llmtypes.Config
		include bool
	}{
		{name: "available", include: true},
		{name: "allowed", config: llmtypes.Config{AllowedTools: []string{"browser"}}, include: true},
		{name: "restricted", config: llmtypes.Config{AllowedTools: []string{"file_read"}}},
		{name: "no tools", config: llmtypes.Config{ExecutionOptions: &llmtypes.ExecutionOptions{NoTools: new(true)}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			environment := NewLocalEnvironment(t.TempDir(), nil, tools.NewBrowserTool(nil))
			manifest, err := environment.Open(t.Context(), RunSpec{Config: test.config})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, environment.Close(t.Context())) })
			_, found := manifest.ToolDefinition("browser")
			assert.Equal(t, test.include, found)
		})
	}
	environment := NewLocalEnvironment(t.TempDir(), nil)
	manifest, err := environment.Open(t.Context(), RunSpec{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, environment.Close(t.Context())) })
	_, found := manifest.ToolDefinition("browser")
	assert.False(t, found, "an ordinary environment does not acquire browser support")
}

func TestLocalEnvironmentCodeModeRequiresOptInAndAuthorization(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, test := range []struct {
		name    string
		config  llmtypes.Config
		include bool
	}{
		{name: "default off"},
		{name: "explicit off", config: llmtypes.Config{CodeMode: "off", AllowedTools: []string{"code_execute"}}},
		{name: "on", config: llmtypes.Config{CodeMode: "on"}, include: true},
		{name: "only", config: llmtypes.Config{CodeMode: "only"}, include: true},
		{name: "legacy allowlist excludes parent", config: llmtypes.Config{CodeMode: "only", AllowedTools: []string{"bash"}}},
		{name: "option enables code mode", config: llmtypes.Config{ExecutionOptions: &llmtypes.ExecutionOptions{CodeMode: new("on")}}, include: true},
		{name: "option disables code mode", config: llmtypes.Config{CodeMode: "only", ExecutionOptions: &llmtypes.ExecutionOptions{CodeMode: new("off")}}},
		{name: "explicit parent allowed", config: llmtypes.Config{CodeMode: "only", AllowedTools: []string{"code_execute", "bash"}}, include: true},
		{name: "no tools", config: llmtypes.Config{CodeMode: "only", ExecutionOptions: &llmtypes.ExecutionOptions{NoTools: new(true)}}},
		{name: "empty allowlist", config: llmtypes.Config{CodeMode: "only", ExecutionOptions: &llmtypes.ExecutionOptions{AllowedTools: new([]string{})}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			environment := NewLocalEnvironment(t.TempDir(), nil)
			manifest, err := environment.Open(t.Context(), RunSpec{Config: test.config})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, environment.Close(t.Context())) })
			definition, found := manifest.ToolDefinition("code_execute")
			assert.Equal(t, test.include, found)
			if found {
				assert.IsType(t, &tools.CodeExecuteTool{}, definition.Tool)
				assert.Contains(t, definition.Description, "catalog.search")
			}
		})
	}
}

func TestSnapshotManifestMarksModelOnlyTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	manifest := snapshotManifest(t.Context(), tools.NewBasicState(t.Context()), nil)
	skill, found := manifest.ToolDefinition("skill")
	require.True(t, found)
	assert.True(t, skill.ModelOnly)
	bash, found := manifest.ToolDefinition("bash")
	require.True(t, found)
	assert.False(t, bash.ModelOnly)
	assert.Equal(t, tooltypes.ShortForTool(bash.Tool), bash.Short)
	assert.NotEmpty(t, bash.Short)
}

func TestLocalEnvironmentPinsManifestForRun(t *testing.T) {
	home := t.TempDir()
	workspace := t.TempDir()
	t.Setenv("HOME", home)

	contextPath := filepath.Join(workspace, "AGENTS.md")
	require.NoError(t, os.WriteFile(contextPath, []byte("# Version one"), 0o644))

	environment := NewLocalEnvironment(workspace, nil)
	config := llmtypes.Config{
		WorkingDirectory: workspace,
		AllowedTools:     []string{"file_read"},
	}
	manifest, err := environment.Open(context.Background(), RunSpec{ConversationID: "conv-1", Config: config})
	require.NoError(t, err)
	t.Cleanup(func() { _ = environment.Close(context.Background()) })

	assert.Equal(t, "# Version one", manifest.Contexts[contextPath])
	require.NoError(t, os.WriteFile(contextPath, []byte("# Version two"), 0o644))
	assert.Equal(t, "# Version one", environment.Manifest().Contexts[contextPath])
	assert.Equal(t, "# Version one", environment.State().DiscoverContexts()[contextPath])

	require.NoError(t, environment.Close(context.Background()))
	manifest, err = environment.Open(context.Background(), RunSpec{ConversationID: "conv-2", Config: config})
	require.NoError(t, err)
	assert.Equal(t, "# Version two", manifest.Contexts[contextPath])
}

func TestLocalEnvironmentManifestIncludesSerializableToolDefinitionsAndPlacement(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	environment := NewLocalEnvironment(workspace, nil)

	manifest, err := environment.Open(context.Background(), RunSpec{Config: llmtypes.Config{
		WorkingDirectory: workspace,
		AllowedTools:     []string{"file_read"},
	}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = environment.Close(context.Background()) })

	fileRead, ok := manifest.ToolDefinition("file_read")
	require.True(t, ok)
	assert.Equal(t, ToolPlacementEnvironment, fileRead.Placement)
	assert.NotEmpty(t, fileRead.Description)
	assert.Equal(t, "object", fileRead.InputSchema["type"])
	require.NotNil(t, fileRead.Tool)

	_, ok = manifest.ToolDefinition("read_conversation")
	assert.False(t, ok)

	fileRead.InputSchema["type"] = "changed"
	unchanged, ok := environment.Manifest().ToolDefinition("file_read")
	require.True(t, ok)
	assert.Equal(t, "object", unchanged.InputSchema["type"])

	payload, err := json.Marshal(fileRead)
	require.NoError(t, err)
	var serialized map[string]any
	require.NoError(t, json.Unmarshal(payload, &serialized))
	assert.NotContains(t, serialized, "Tool")
	assert.NotContains(t, serialized, "tool")
}

func TestManifestCloneDeepCopiesToolSchemas(t *testing.T) {
	manifest := Manifest{
		Tools: []ToolDefinition{{
			Name:         "nested",
			OutputSchema: map[string]any{"properties": map[string]any{"count": map[string]any{"type": "integer"}}},
			InputSchema: map[string]any{
				"properties": map[string]any{
					"path": map[string]any{
						"type": "string",
						"enum": []any{"one", "two"},
					},
				},
			},
		}},
		Config: &EnvironmentConfig{SystemInformation: &llmtypes.SystemInformation{
			Platform:  "darwin",
			OSVersion: "macOS 26.0",
			Date:      "2026-08-09",
		}},
	}

	clone := manifest.Clone()
	properties := clone.Tools[0].InputSchema["properties"].(map[string]any)
	path := properties["path"].(map[string]any)
	path["type"] = "integer"
	path["enum"].([]any)[0] = "changed"

	originalProperties := manifest.Tools[0].InputSchema["properties"].(map[string]any)
	originalPath := originalProperties["path"].(map[string]any)
	assert.Equal(t, "string", originalPath["type"])
	assert.Equal(t, []any{"one", "two"}, originalPath["enum"])
	clone.Tools[0].OutputSchema["properties"].(map[string]any)["count"].(map[string]any)["type"] = "string"
	assert.Equal(t, "integer", manifest.Tools[0].OutputSchema["properties"].(map[string]any)["count"].(map[string]any)["type"])

	clone.Config.SystemInformation.Platform = "linux"
	assert.Equal(t, "darwin", manifest.Config.SystemInformation.Platform)
}

func TestManifestToolNamesSkipsEmptyDefinitions(t *testing.T) {
	manifest := Manifest{Tools: []ToolDefinition{{Name: "file_read"}, {}, {Name: "bash"}}}

	assert.Equal(t, []string{"file_read", "bash"}, manifest.ToolNames())
}

func TestLocalEnvironmentExecutesWorkspaceRecipeCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	recipeDir := filepath.Join(workspace, ".kodelet", "recipes")
	require.NoError(t, os.MkdirAll(recipeDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(recipeDir, "review.md"), []byte(`---
description: Review the workspace
allowed_tools:
  - file_read
---
Review this workspace carefully.`), 0o644))

	environment := NewLocalEnvironment(workspace, nil)
	result, err := environment.ExecuteCommand(context.Background(), CommandRequest{
		Message: "/review focus on tests",
		RunSpec: RunSpec{Config: llmtypes.Config{WorkingDirectory: workspace}},
	})
	require.NoError(t, err)

	assert.True(t, result.Matched)
	assert.Equal(t, CommandActionRunAgent, result.Action)
	assert.Equal(t, "review", result.CommandName)
	assert.Contains(t, result.Prompt, "Review this workspace carefully.")
	assert.Contains(t, result.Prompt, "focus on tests")
	assert.Equal(t, []string{"file_read"}, result.AllowedTools)
}

func TestLocalEnvironmentRejectsRecipeChangesAfterManifestIsPinned(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	recipeDir := filepath.Join(workspace, ".kodelet", "recipes")
	require.NoError(t, os.MkdirAll(recipeDir, 0o755))
	recipePath := filepath.Join(recipeDir, "review.md")
	require.NoError(t, os.WriteFile(recipePath, []byte("Review version one."), 0o644))

	environment := NewLocalEnvironment(workspace, nil)
	manifest, err := environment.Open(t.Context(), RunSpec{Config: llmtypes.Config{WorkingDirectory: workspace}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = environment.Close(t.Context()) })
	var commandDigest string
	for _, command := range manifest.Commands {
		if command.Name == "review" {
			commandDigest = command.Digest
		}
	}
	assert.NotEmpty(t, commandDigest)

	require.NoError(t, os.WriteFile(recipePath, []byte("Review version two."), 0o644))
	_, err = environment.ExecuteCommand(t.Context(), CommandRequest{
		Message: "/review",
		RunSpec: RunSpec{Config: llmtypes.Config{WorkingDirectory: workspace}},
	})
	require.ErrorContains(t, err, "changed after the run opened")

	require.NoError(t, environment.Close(t.Context()))
	_, err = environment.Open(t.Context(), RunSpec{Config: llmtypes.Config{WorkingDirectory: workspace}})
	require.NoError(t, err)
	result, err := environment.ExecuteCommand(t.Context(), CommandRequest{
		Message: "/review",
		RunSpec: RunSpec{Config: llmtypes.Config{WorkingDirectory: workspace}},
	})
	require.NoError(t, err)
	assert.Contains(t, result.Prompt, "version two")

	require.NoError(t, os.Remove(recipePath))
	_, err = environment.ExecuteCommand(t.Context(), CommandRequest{
		Message: "/review",
		RunSpec: RunSpec{Config: llmtypes.Config{WorkingDirectory: workspace}},
	})
	require.ErrorContains(t, err, "pinned recipe '/review' is no longer available")
}

func TestLocalEnvironmentLifecycleAndToolExecutionFromProvidedState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	filePath := filepath.Join(workspace, "hello.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("hello environment\n"), 0o600))
	baseConfig := llmtypes.Config{WorkingDirectory: workspace, AllowedTools: []string{"bash", "file_read"}}
	state := tools.NewBasicState(t.Context(),
		tools.WithWorkingDirectory(workspace),
		tools.WithLLMConfig(baseConfig),
		tools.WithMainTools(),
	)
	runtime := extensions.EmptyRuntime()
	t.Cleanup(func() { require.NoError(t, runtime.Close()) })
	environment := NewLocalEnvironmentFromState(state, runtime)
	environment.SetExtensions(runtime)

	spec := RunSpec{
		ConversationID: "conversation-1",
		Config: llmtypes.Config{
			WorkingDirectory: workspace,
			Provider:         "openai",
			Model:            "gpt-test",
			AllowedTools:     []string{"file_read"},
		},
		Metadata:  map[string]any{"recipe_name": "metadata-recipe"},
		InvokedBy: "test",
	}
	manifest, err := environment.Open(t.Context(), spec)
	require.NoError(t, err)
	assert.True(t, environment.IsOpen())
	assert.Equal(t, workspace, manifest.WorkingDirectory)
	assert.Equal(t, workspace, environment.State().WorkingDirectory())
	assert.NotEmpty(t, environment.State().BasicTools())
	assert.NotEmpty(t, environment.State().Tools())
	assert.Equal(t, state.GetLLMConfig(), environment.State().GetLLMConfig())
	environment.State().LockFile(filePath)
	environment.State().UnlockFile(filePath)

	_, err = environment.Open(t.Context(), spec)
	require.ErrorContains(t, err, "already open")

	message, err := environment.ProcessUserMessage(t.Context(), "hello")
	require.NoError(t, err)
	assert.Equal(t, "hello", message)
	require.NoError(t, environment.DispatchAgentStart(t.Context()))
	require.NoError(t, environment.DispatchTurnStart(t.Context(), 2))
	initDecision, err := environment.ProcessAgentInit(t.Context(), "prompt", []string{"file_read"})
	require.NoError(t, err)
	assert.Equal(t, "prompt", initDecision.SystemPrompt)
	assert.Equal(t, []string{"file_read"}, initDecision.AllowedTools)
	_, err = environment.DispatchTurnEnd(t.Context(), "done", 3)
	require.NoError(t, err)
	followUps, err := environment.DispatchAgentEnd(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, followUps)

	callDecision, err := environment.DispatchToolCall(t.Context(), ToolRequest{Name: "file_read", Input: `{}`, ToolCallID: "call-1"})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, callDecision.Input)
	structured := tooltypes.StructuredToolResult{ToolName: "file_read", Success: true}
	updateDecision, err := environment.DispatchToolUpdate(t.Context(), ToolOutputRequest{Name: "file_read", Input: `{}`, ToolCallID: "call-1", StructuredResult: structured})
	require.NoError(t, err)
	assert.True(t, updateDecision.Accepted)
	resultDecision, err := environment.DispatchToolResult(t.Context(), ToolOutputRequest{Name: "file_read", Input: `{}`, ToolCallID: "call-1", StructuredResult: structured})
	require.NoError(t, err)
	assert.True(t, resultDecision.Accepted)
	assert.True(t, environment.CanStreamToolUpdates())

	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{
		Name:       "file_read",
		Input:      `{"file_path":"` + filePath + `","offset":1,"line_limit":10}`,
		ToolCallID: "call-read",
	}, func(ToolUpdate) {})
	require.NoError(t, err)
	assert.Contains(t, execution.Result.AssistantFacing(), "hello environment")
	assert.True(t, execution.StructuredResult.Success)

	blocked, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "bash", Input: `{"command":"echo no"}`, ToolCallID: "call-blocked"}, nil)
	require.NoError(t, err)
	assert.True(t, blocked.Result.IsError())
	assert.Contains(t, blocked.Result.GetError(), "not allowed")

	environment.ApplyCommandResult(CommandResult{
		Matched:      true,
		RecipeName:   "updated-recipe",
		AllowedTools: []string{"bash"},
	})
	pinned := environment.runSpec()
	assert.Equal(t, "updated-recipe", pinned.Config.RecipeName)
	assert.Equal(t, []string{"bash"}, pinned.Config.AllowedTools)

	plain, err := environment.ExecuteCommand(t.Context(), CommandRequest{Message: "not a command", RunSpec: spec})
	require.NoError(t, err)
	assert.False(t, plain.Matched)
	_, err = environment.ExecuteCommand(t.Context(), CommandRequest{Message: "/goal", RunSpec: spec})
	require.ErrorContains(t, err, "not available in the pinned run manifest")
	rename, err := environment.ExecuteCommand(t.Context(), CommandRequest{Message: "/rename new name", RunSpec: spec})
	require.NoError(t, err)
	assert.False(t, rename.Matched)

	require.NoError(t, environment.Close(t.Context()))
	assert.False(t, environment.IsOpen())
	assert.Empty(t, environment.Manifest().WorkingDirectory)
	assert.Equal(t, state, environment.State())
}

func TestLocalEnvironmentCloseWithOutcome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	environment := NewLocalEnvironment(workspace, nil)
	type lifecycleEvent struct {
		Event   string                          `json:"event"`
		Context extensions.ExtensionCallContext `json:"context"`
		Payload llmtypes.AgentRunOutcome        `json:"payload"`
	}
	finished := make(chan lifecycleEvent, 4)
	local, hook := net.Pipe()
	require.NoError(t, hook.SetDeadline(time.Now().Add(5*time.Second)))
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = local.Close()
		_ = hook.Close()
		<-done
	})
	go func() {
		defer close(done)
		defer func() { _ = hook.Close() }()
		reader := bufio.NewReader(hook)
		for {
			if _, err := reader.Peek(1); err != nil {
				return
			}
			var length int
			_, err := fmt.Fscanf(reader, "Content-Length: %d\r\n\r\n", &length)
			if !assert.NoError(t, err) {
				return
			}
			body := make([]byte, length)
			_, err = io.ReadFull(reader, body)
			if !assert.NoError(t, err) {
				return
			}
			var request struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params lifecycleEvent `json:"params"`
			}
			if !assert.NoError(t, json.Unmarshal(body, &request)) {
				return
			}
			var result any = extensions.EventResult{FollowUpMessages: []string{"continue"}}
			if request.Method == "extension.initialize" {
				result = extensions.InitializeResult{
					Name: "lifecycle",
					Subscriptions: []extensions.Subscription{
						{Event: extensions.EventAgentEnd}, {Event: extensions.EventAgentFinished},
					},
				}
			} else if request.Params.Event == extensions.EventAgentFinished {
				assert.True(t, environment.IsOpen(), "dispatch precedes snapshot release")
				finished <- request.Params
			}
			response, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
			if !assert.NoError(t, err) {
				return
			}
			_, err = fmt.Fprintf(hook, "Content-Length: %d\r\n\r\n%s", len(response), response)
			if !assert.NoError(t, err) {
				return
			}
		}
	}()
	manager := extensions.NewRuntimeManager()
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	config := extensions.DefaultConfig()
	config.DiscoverPath = false
	runtime, release, err := manager.RuntimeWithAttachmentsForIsolatedLease(
		t.Context(), t.Context(), workspace, config, extensions.ExtensionCallContext{},
		[]extensions.Attachment{{ID: "lifecycle", Transport: local}},
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, release()) })
	environment.SetExtensions(runtime)
	spec := RunSpec{ConversationID: "conversation"}
	outcome := llmtypes.NewAgentRunOutcome(context.Canceled, "")

	_, err = environment.Open(t.Context(), spec)
	require.NoError(t, err)
	require.NoError(t, environment.DispatchAgentStart(t.Context()))
	followUps, err := environment.DispatchAgentEnd(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, followUps, 1)
	assert.Equal(t, "continue", followUps[0].Text)
	assert.NotEmpty(t, followUps[0].ExtensionID)
	assert.Empty(t, finished, "continuation is not terminal")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.NoError(t, environment.CloseWithOutcome(ctx, outcome))
	require.NoError(t, environment.CloseWithOutcome(ctx, outcome))
	assert.False(t, environment.IsOpen())
	require.Len(t, finished, 1, "canceled cleanup dispatches exactly once")
	event := <-finished
	assert.Equal(t, outcome, event.Payload)
	assert.Equal(t, spec.ConversationID, event.Context.ConversationID)

	// Plain Close is used to release a snapshot during reload, not to end a run.
	_, err = environment.Open(t.Context(), spec)
	require.NoError(t, err)
	require.NoError(t, environment.DispatchAgentStart(t.Context()))
	require.NoError(t, environment.Close(t.Context()))
	_, err = environment.Open(t.Context(), spec)
	require.NoError(t, err)
	require.NoError(t, environment.CloseWithOutcome(t.Context(), outcome))
	assert.Empty(t, finished, "plain close and runs without agent.start are silent")
}

func TestLocalEnvironmentHandlesClosedAndNilReceivers(t *testing.T) {
	workspace := t.TempDir()
	environment := NewLocalEnvironment(workspace, nil)
	execution, err := environment.ExecuteTool(t.Context(), ToolRequest{Name: "file_read", Input: `{}`, ToolCallID: "call-1"}, nil)
	require.NoError(t, err)
	assert.True(t, execution.Result.IsError())
	assert.Contains(t, execution.Result.GetError(), "not open")

	environment.ApplyCommandResult(CommandResult{Matched: true, RecipeName: "ignored"})
	environment.ApplyCommandResult(CommandResult{})
	assert.Nil(t, environment.State())

	var nilEnvironment *LocalEnvironment
	assert.False(t, nilEnvironment.IsOpen())
	assert.Empty(t, nilEnvironment.Manifest())
	assert.Nil(t, nilEnvironment.State())
	nilEnvironment.SetExtensions(nil)
	nilEnvironment.ApplyCommandResult(CommandResult{Matched: true})
	require.NoError(t, nilEnvironment.Close(t.Context()))
	message, err := nilEnvironment.ProcessUserMessage(t.Context(), "hello")
	require.NoError(t, err)
	assert.Equal(t, "hello", message)
	assert.True(t, nilEnvironment.CanStreamToolUpdates())

	_, err = nilEnvironment.Open(t.Context(), RunSpec{})
	require.ErrorContains(t, err, "required")
}

func TestEnvironmentToolAllowed(t *testing.T) {
	assert.True(t, environmentToolAllowed(llmtypes.Config{}, "bash"))
	assert.True(t, environmentToolAllowed(llmtypes.Config{AllowedTools: []string{" file_read "}}, "file_read"))
	assert.False(t, environmentToolAllowed(llmtypes.Config{AllowedTools: []string{"file_read"}}, "grep_tool"))
	for _, name := range []string{"grep_tool", "glob_tool"} {
		config := llmtypes.Config{AllowedTools: []string{"file_read"}, EnableFSSearchTools: true}
		assert.True(t, environmentToolAllowed(config, name), "legacy search tools are additive")
		assert.Equal(t, tooltypes.OutcomeBlockedByExtension, TurnTools{"file_read"}.Denial(config, name))

		config.ExecutionOptions = &llmtypes.ExecutionOptions{EnableFSSearchTools: new(false)}
		assert.False(t, environmentToolAllowed(config, name), "explicit search disable wins")
		config.ExecutionOptions = &llmtypes.ExecutionOptions{AllowedTools: new([]string{name})}
		assert.False(t, environmentToolAllowed(config, name), "explicit selection intersects the legacy ceiling")
	}
}
