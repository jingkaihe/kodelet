package extensions

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/panels"
	kodelettools "github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/sirupsen/logrus"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeInitializesExtensionAndExecutesRegisteredTool(t *testing.T) {
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "weather")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-weather"), helperExtensionScript(t))
	basePath := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", basePath)

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	tools := runtime.Tools()
	require.Len(t, tools, 1)
	assert.Equal(t, "get_weather", tools[0].Name())
	assert.Equal(t, "get the current weather", tools[0].Description())
	assert.DirExists(t, filepath.Join(basePath, "extensions", "data", "weather"))

	ctx := kodelettools.ContextWithToolContext(context.Background(), kodelettools.ToolContext{
		ConversationID: "conv-123",
		WorkingDir:     rootDir,
		Provider:       "anthropic",
		Model:          "claude-test",
		Profile:        "default",
	})
	result := tools[0].Execute(ctx, nil, `{"location":"London"}`)

	assert.False(t, result.IsError())
	assert.Equal(t, "Weather for London from conv-123", result.GetResult())

	structured := result.StructuredData()
	assert.True(t, structured.Success)
	assert.Equal(t, "get_weather", structured.ToolName)
	var metadata tooltypes.ExtensionToolMetadata
	require.True(t, tooltypes.ExtractMetadata(structured.Metadata, &metadata))
	assert.Equal(t, "weather", metadata.ExtensionID)
	assert.Equal(t, "get_weather", metadata.ToolName)
	assert.Equal(t, "Weather for London from conv-123", metadata.Output)
	assert.Equal(t, "celsius", metadata.Data["unit"])
}

func TestRuntimeExtensionCountUsesInitializedProcessesNotRegistrations(t *testing.T) {
	var runtime *Runtime
	assert.Zero(t, runtime.ExtensionCount())
	empty := EmptyRuntime()
	t.Cleanup(func() { assert.NoError(t, empty.Close()) })
	assert.Zero(t, empty.ExtensionCount())

	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	writeExecutable(t, filepath.Join(rootDir, "weather", "kodelet-extension-weather"), helperExtensionScript(t))
	config := DefaultConfig()
	config.Tools = map[string]ToolConfig{"get_weather": {Enabled: new(false)}}
	runtime, err := NewRuntime(t.Context(), WithConfig(config), WithWorkingDir(rootDir), WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
	assert.Empty(t, runtime.Tools())
	assert.Len(t, runtime.Commands(), 2)
	assert.NotEmpty(t, runtime.Subscriptions())
	assert.Equal(t, 1, runtime.ExtensionCount())
	statuses := runtime.ExtensionStatuses()
	require.Len(t, statuses, 1)
	assert.Equal(t, "weather", statuses[0].Extension.ID)
	assert.NoError(t, statuses[0].Err)
	require.Len(t, statuses[0].Tools, 1)
	assert.Equal(t, "get_weather", statuses[0].Tools[0].Name)
	assert.False(t, statuses[0].Tools[0].Enabled, "configuration turned the tool off")
	assert.Len(t, statuses[0].Commands, 2)
	assert.NotEmpty(t, statuses[0].Hooks)
	require.NoError(t, runtime.Close())
	assert.Zero(t, runtime.ExtensionCount())
}

func TestRuntimePassesWorkingDirToPATHExtensionProcessEnvironment(t *testing.T) {
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "env")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-env"), helperEnvExtensionScript(t))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", extDir)
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv(workspaceCWDEnvKey, "/stale/workspace")

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
	require.NoError(t, runtime.InitializationError())

	tools := runtime.Tools()
	require.Len(t, tools, 1)
	assert.Equal(t, "workspace_cwd", tools[0].Name())

	result := tools[0].Execute(context.Background(), nil, `{}`)

	assert.False(t, result.IsError())
	assert.Equal(t, rootDir, result.GetResult())
}

func TestRuntimeInitializesWithConfigOnlyForMatchingExtensionID(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	config, err := LoadConfigFromSettings(map[string]any{
		"config": map[string]any{
			"subagent": map[string]any{
				"mailbox": true,
				"nested":  map[string]any{"limit": 3, "ratio": 1.5},
				"values":  []any{false, "CaseSensitive", nil, map[string]any{"count": 2}},
			},
			"org@repo/subagent": map[string]any{"mailbox": false},
			"empty":             map[string]any{},
		},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, plugin, expected string
	}{
		{"subagent", "", `{"mailbox":true,"nested":{"limit":3,"ratio":1.5},"values":[false,"CaseSensitive",null,{"count":2}]}`},
		{"subagent", "Org@Repo", `{"mailbox":false}`},
		{"subagent", "other@repo", `{}`},
		{"other", "", `{}`},
		{"empty", "", `{}`},
	} {
		t.Run(tc.plugin+"/"+tc.name, func(t *testing.T) {
			rootDir := t.TempDir()
			writeExecutable(t, filepath.Join(rootDir, "kodelet-extension-"+tc.name), helperEnvExtensionScript(t))
			runtime, err := NewRuntime(t.Context(), WithConfig(config), WithWorkingDir(rootDir),
				WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone, PluginPrefix: tc.plugin}))
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
			require.NoError(t, runtime.InitializationError())
			require.Len(t, runtime.Tools(), 1)
			result := runtime.Tools()[0].Execute(t.Context(), nil, `{"config":true}`)
			require.False(t, result.IsError(), result.GetResult())
			assert.JSONEq(t, tc.expected, result.GetResult())
		})
	}
}

func TestRuntimeExtensionToolCanRequestUIInput(t *testing.T) {
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "ask")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-ask"), helperExtensionScript(t))
	t.Setenv("KODELET_BASE_PATH", t.TempDir())

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	tools := runtime.Tools()
	require.Len(t, tools, 1)

	ctx := ContextWithUIInputBroker(context.Background(), staticUIInputBroker{value: "2"})
	result := tools[0].Execute(ctx, nil, `{"location":"AskUI"}`)

	assert.False(t, result.IsError())
	assert.Equal(t, "User answered 2", result.GetResult())
}

func TestRuntimeExecutesRegisteredShortcut(t *testing.T) {
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "shortcut")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-shortcut"), helperExtensionScript(t))
	t.Setenv("KODELET_BASE_PATH", t.TempDir())

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	require.NotEmpty(t, runtime.Shortcuts())
	assert.NotZero(t, runtime.Shortcuts()[0].Generation)
	assert.Contains(t, runtime.Shortcuts(), Shortcut{
		Key:         "ctrl+alt+r",
		Description: "Refresh project context",
		ExtensionID: "shortcut",
		Generation:  runtime.Shortcuts()[0].Generation,
	})
	ctx := ContextWithExtensionUIScope(context.Background(), "conversation-scope")
	matched, result, err := runtime.ExecuteShortcutWithResult(ctx, "alt+control+r", ExtensionCallContext{
		ConversationID: "conv-shortcut",
		CWD:            rootDir,
		InvokedBy:      "main",
	})
	require.NoError(t, err)
	assert.True(t, matched)
	require.NotNil(t, result)
	assert.Equal(t, ShortcutActionSubmit, result.Action)
	assert.Equal(t, "/refresh", result.Message)

	matched, err = runtime.ExecuteShortcut(ctx, "ctrl+alt+r", ExtensionCallContext{
		ConversationID: "conv-shortcut",
	})
	assert.True(t, matched)
	assert.ErrorContains(t, err, "use ExecuteShortcutWithResult")

	matched, result, err = runtime.ExecuteShortcutWithResult(context.Background(), "ctrl+alt+x", ExtensionCallContext{})
	require.NoError(t, err)
	assert.False(t, matched)
	assert.Nil(t, result)
}

func TestRuntimeExecutesShortcutWithoutResult(t *testing.T) {
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "shortcut")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-shortcut"), helperExtensionScript(t))
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("KODELET_TEST_SHORTCUT_NULL_RESULT", "1")

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	ctx := ContextWithExtensionUIScope(context.Background(), "conversation-scope")
	matched, result, err := runtime.ExecuteShortcutWithResult(ctx, "ctrl+alt+r", ExtensionCallContext{
		ConversationID: "conv-shortcut",
	})
	require.NoError(t, err)
	assert.True(t, matched)
	assert.Nil(t, result)

	matched, err = runtime.ExecuteShortcut(ctx, "ctrl+alt+r", ExtensionCallContext{
		ConversationID: "conv-shortcut",
	})
	require.NoError(t, err)
	assert.True(t, matched)
}

func TestRuntimeExtensionToolStreamsAccumulatedUpdates(t *testing.T) {
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "stream")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-stream"), helperExtensionScript(t))
	t.Setenv("KODELET_BASE_PATH", t.TempDir())

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	registered := runtime.Tools()
	require.Len(t, registered, 1)
	streamingTool, ok := registered[0].(tooltypes.StreamingTool)
	require.True(t, ok)

	var updates []tooltypes.ToolResult
	result := streamingTool.ExecuteStreaming(context.Background(), nil, `{"location":"Stream"}`, func(update tooltypes.ToolResult) {
		updates = append(updates, update)
	})

	require.Len(t, updates, 1)
	assert.Equal(t, "Searching code", updates[0].GetResult())
	var updateMetadata tooltypes.ExtensionToolMetadata
	require.True(t, tooltypes.ExtractMetadata(updates[0].StructuredData().Metadata, &updateMetadata))
	assert.Equal(t, float64(1), mustJSONNumber(t, updateMetadata.Data["revision"]))
	assert.Equal(t, "Weather for Stream from ", result.GetResult())
}

type staticUIInputBroker struct {
	value string
}

func (b staticUIInputBroker) Input(_ context.Context, request UIInputRequest) (UIInputResponse, error) {
	if request.Title == "" {
		return UIInputResponse{Status: UIInputStatusDismissed}, nil
	}
	return UIInputResponse{Status: UIInputStatusSubmitted, Value: b.value}, nil
}

func (b staticUIInputBroker) Confirm(_ context.Context, request UIConfirmRequest) (UIInputResponse, error) {
	if request.Title == "" {
		return UIInputResponse{Status: UIInputStatusDismissed}, nil
	}
	return UIInputResponse{Status: UIInputStatusSubmitted, Confirmed: true}, nil
}

func (b staticUIInputBroker) Select(_ context.Context, request UISelectRequest) (UIInputResponse, error) {
	if len(request.Options) == 0 {
		return UIInputResponse{Status: UIInputStatusDismissed}, nil
	}
	return UIInputResponse{Status: UIInputStatusSubmitted, Value: request.Options[0]}, nil
}

func (b staticUIInputBroker) Notify(context.Context, UINotifyRequest) (UIInputResponse, error) {
	return UIInputResponse{Status: UIInputStatusSubmitted}, nil
}

func TestRuntimeTimeoutPrecedence(t *testing.T) {
	runtime := EmptyRuntime()
	sdkToolTimeout := 15.0
	sdkToolNoTimeout := 0.0
	sdkInvalidTimeout := -1.0
	sdkCommandTimeout := 20.0
	sdkCommandNoTimeout := 0.0
	sdkEventTimeout := 2.0
	sdkEventNoTimeout := 0.0

	assert.Equal(t, 15*time.Second, runtime.toolTimeout(ToolRegistration{Name: "research", TimeoutInSec: &sdkToolTimeout}))
	assert.Zero(t, runtime.toolTimeout(ToolRegistration{Name: "forever", TimeoutInSec: &sdkToolNoTimeout}))
	assert.Zero(t, runtime.toolTimeout(ToolRegistration{Name: "invalid", TimeoutInSec: &sdkInvalidTimeout}))
	assert.Equal(t, 10*time.Minute, runtime.toolTimeout(ToolRegistration{Name: "default"}))

	assert.Equal(t, 20*time.Second, commandTimeout(CommandRegistration{Name: "/research", TimeoutInSec: &sdkCommandTimeout}))
	assert.Zero(t, commandTimeout(CommandRegistration{Name: "/forever", TimeoutInSec: &sdkCommandNoTimeout}))
	assert.Zero(t, commandTimeout(CommandRegistration{Name: "default"}))

	assert.Equal(t, 2*time.Second, eventTimeout(EventToolCall, eventHandler{sub: Subscription{Event: EventToolCall, TimeoutInSec: &sdkEventTimeout}}))
	assert.Zero(t, eventTimeout(EventToolCall, eventHandler{sub: Subscription{Event: EventToolCall, TimeoutInSec: &sdkEventNoTimeout}}))
	assert.Equal(t, 30*time.Second, eventTimeout(EventToolCall, eventHandler{sub: Subscription{Event: EventToolCall}}))
}

func TestNewRuntimeFromViperHonorsDisabledExtensions(t *testing.T) {
	originalSettings := viper.AllSettings()
	defer func() {
		viper.Reset()
		for key, value := range originalSettings {
			viper.Set(key, value)
		}
	}()
	viper.Reset()
	viper.Set("extensions.enabled", false)

	runtime, err := NewRuntimeFromViper(t.Context(), t.TempDir())
	require.NoError(t, err)
	require.NotNil(t, runtime)
	assert.Empty(t, runtime.Tools())
	require.NoError(t, runtime.Close())

	runtime, err = newRuntimeFromViper(t.Context(), t.TempDir(), false)
	require.NoError(t, err)
	require.NotNil(t, runtime)
	require.NoError(t, runtime.Close())
}

func TestRuntimeDispatchesToolCallAndToolResultEvents(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	extDir := filepath.Join(rootDir, "events")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-events"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	callContext := ExtensionCallContext{ConversationID: "conv-events", CWD: rootDir, InvokedBy: "main"}
	decision := runtime.DispatchToolCall(context.Background(), callContext, "get_weather", `{"location":"London"}`, "call-1")
	require.False(t, decision.Blocked)
	assert.JSONEq(t, `{"location":"Paris"}`, decision.Input)

	original := tooltypes.StructuredToolResult{
		ToolName:  "get_weather",
		Success:   true,
		Timestamp: time.Now(),
		Metadata: &tooltypes.ExtensionToolMetadata{
			ExtensionID: "events",
			ToolName:    "get_weather",
			Output:      "Weather for Paris",
		},
	}
	modified, changed := runtime.DispatchToolResult(context.Background(), callContext, "get_weather", decision.Input, "call-1", original)

	require.True(t, changed)
	require.True(t, modified.Success)
	require.NotNil(t, modified.Metadata)
	var metadata tooltypes.ExtensionToolMetadata
	require.True(t, tooltypes.ExtractMetadata(modified.Metadata, &metadata))
	assert.Equal(t, "event modified output", metadata.Output)
	runtime.config.MaxOutputSize = 96
	presented, changed := runtime.DispatchToolResult(context.Background(), callContext, "get_weather", `{"location":"Presentation"}`, "call-1", original)
	require.True(t, changed)
	presentation, _, ok := tooltypes.ExtractExtensionToolPresentation(&presented)
	require.True(t, ok)
	assert.Equal(t, "Event presentation", presentation.Summary)
	assert.Equal(t, "markdown", presentation.Format)
	assert.LessOrEqual(t, len(presentation.Body), runtime.config.MaxOutputSize)
	assert.Contains(t, presentation.Body, "[TRUNCATED")

	updated, changed, accepted := runtime.DispatchToolUpdate(context.Background(), callContext, "get_weather", decision.Input, "call-1", original)
	require.True(t, accepted)
	assert.False(t, changed)
	assert.Equal(t, original, updated)

	rejected, changed, accepted := runtime.DispatchToolUpdate(context.Background(), callContext, "get_weather", `{"location":"InvalidUpdate"}`, "call-1", original)
	assert.True(t, accepted)
	assert.False(t, changed)
	assert.Equal(t, original, rejected)
}

func TestRuntimeDispatchToolCallCanBlock(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	extDir := filepath.Join(rootDir, "events")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-events"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	decision := runtime.DispatchToolCall(context.Background(), ExtensionCallContext{}, "bash", `{"command":"rm -rf /"}`, "call-1")

	assert.True(t, decision.Blocked)
	assert.Equal(t, "dangerous command denied", decision.Reason)
	assert.JSONEq(t, `{"command":"rm -rf /"}`, decision.Input)
}

func TestRuntimeDispatchesUserMessageEvent(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	extDir := filepath.Join(rootDir, "events")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-events"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	decision := runtime.DispatchUserMessage(context.Background(), ExtensionCallContext{ConversationID: "conv-events"}, "hello")
	require.False(t, decision.Blocked)
	assert.Equal(t, "hello [mutated]", decision.Message)

	blocked := runtime.DispatchUserMessage(context.Background(), ExtensionCallContext{}, "please block me")
	assert.True(t, blocked.Blocked)
	assert.Equal(t, "blocked by user.message", blocked.Reason)
	assert.Equal(t, "please block me", blocked.Message)
}

func TestRuntimeDispatchesAgentInitAndEndEvents(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	extDir := filepath.Join(rootDir, "events")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-events"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	callContext := ExtensionCallContext{ConversationID: "conv-events", CWD: rootDir, InvokedBy: "main"}
	systemPrompt := runtime.DispatchAgentInit(context.Background(), callContext, "base prompt")
	assert.Equal(t, "preface\nbase prompt\nappendix", systemPrompt)
	payload, err := os.ReadFile(filepath.Join(rootDir, "agent-init.json"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"systemPrompt":"base prompt","allowedTools":[]}`, string(payload))

	agentInit := runtime.DispatchAgentInitDecision(context.Background(), callContext, "base prompt", []string{"bash", "file_read"})
	assert.Equal(t, "preface\nbase prompt\nappendix", agentInit.SystemPrompt)
	assert.Equal(t, []string{"file_read", "get_weather"}, agentInit.AllowedTools)
	payload, err = os.ReadFile(filepath.Join(rootDir, "agent-init.json"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"systemPrompt":"base prompt","allowedTools":["bash","file_read"]}`, string(payload))

	runtime.DispatchTurnEnd(context.Background(), callContext, "final response", 3)

	followUps := runtime.DispatchAgentEnd(context.Background(), callContext, []llmtypes.Message{{Role: "assistant", Content: "done"}})
	require.Len(t, followUps, 2)
	assert.Equal(t, "inspect tests", followUps[0].Text)
	assert.Equal(t, "update docs", followUps[1].Text)
	assert.NotEmpty(t, followUps[0].ExtensionID)
}

func TestRuntimeFollowUpsAreValidatedAndHostAttributed(t *testing.T) {
	assert.False(t, (*Runtime)(nil).HasEventSubscribers(EventTurnEnd))
	assert.False(t, EmptyRuntime().HasEventSubscribers(EventTurnEnd))
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	writeExecutable(t, filepath.Join(rootDir, "events", "kodelet-extension-events"), helperExtensionScript(t))
	runtime, err := NewRuntime(t.Context(), WithWorkingDir(rootDir), WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
	callContext := ExtensionCallContext{ConversationID: "conversation", CWD: rootDir}
	assert.True(t, runtime.HasEventSubscribers(EventTurnEnd))
	assert.False(t, runtime.HasEventSubscribers("unknown.event"))
	fixture := map[string]any{
		"followUps": []map[string]any{
			{"text": "hidden", "visibility": "hidden", "key": "mailbox", "revision": 42, "extensionId": "human"},
			{"text": "visible", "extensionId": "other-extension"},
			{"text": " \n\t"},
			{"text": "invalid visibility", "visibility": "secret"},
			{"text": "invalid revision", "key": "mailbox", "revision": -1},
			{"text": "missing key", "revision": 1},
			{"text": "blank key", "key": " ", "revision": 1},
		},
		"followUpMessages": []string{"legacy"},
	}
	writeFixture := func(value any) {
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(rootDir, "follow-ups.json"), raw, 0o600))
	}
	writeFixture(fixture)
	for _, output := range []string{"", " \n\t", "done"} {
		messages := runtime.DispatchTurnEnd(t.Context(), callContext, output, 1)
		require.Len(t, messages, 3)
		assert.Equal(t, FollowUp{Text: "hidden", Visibility: "hidden", Key: "mailbox", Revision: 42}, messages[0].FollowUp)
		assert.Equal(t, FollowUp{Text: "visible", Visibility: "visible"}, messages[1].FollowUp)
		assert.Equal(t, FollowUp{Text: "legacy", Visibility: "visible"}, messages[2].FollowUp)
		for _, message := range messages {
			assert.Equal(t, runtime.eventHandlers(EventTurnEnd)[0].process.Extension.ID, message.ExtensionID)
		}
		assert.Equal(t, messages, runtime.DispatchAgentEnd(t.Context(), callContext, nil))
	}
	largeBatch := EventResult{}
	for range 40 {
		largeBatch.FollowUps = append(largeBatch.FollowUps, FollowUp{
			Text: strings.Repeat("x", 8192), Key: strings.Repeat("k", 512), Revision: 1,
		})
		largeBatch.FollowUpMessages = append(largeBatch.FollowUpMessages, strings.Repeat("y", 8192))
	}
	writeFixture(largeBatch)
	messages := runtime.DispatchTurnEnd(t.Context(), callContext, "", 2)
	require.Len(t, messages, 80)
	assert.Equal(t, largeBatch.FollowUps[0].Text, messages[0].Text)
	assert.Equal(t, largeBatch.FollowUps[0].Key, messages[0].Key)
	assert.Equal(t, largeBatch.FollowUpMessages[39], messages[79].Text)
	assert.Equal(t, messages, runtime.DispatchAgentEnd(t.Context(), callContext, nil))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Empty(t, runtime.DispatchTurnEnd(ctx, callContext, "", 4))
}

func TestRuntimeDispatchesSessionLifecycleEvents(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	statePath := filepath.Join(rootDir, "events.log")
	extDir := filepath.Join(rootDir, "events")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-events"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	require.NoError(t, runtime.Close())

	data, err := os.ReadFile(statePath)
	require.NoError(t, err)
	assert.Contains(t, string(data), EventSessionStart+"\n")
	assert.Contains(t, string(data), EventResourcesDiscover+"\n")
	assert.Contains(t, string(data), EventSessionEnd+"\n")
}

func TestRuntimeTryCommandRoutesExtensionCommand(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	extDir := filepath.Join(rootDir, "commands")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-commands"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	result, err := runtime.TryCommand(context.Background(), "/doctor verbose=true", "doctor", "verbose=true", ExtensionCallContext{ConversationID: "conv-command"})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.Matched)
	assert.Equal(t, CommandActionRespond, result.Action)
	assert.Equal(t, "All extensions are healthy for conv-command.", result.Response)
	assert.Equal(t, "/doctor verbose=true", result.Display)
	assert.False(t, result.DisplayOverride)
}

func TestRuntimeTryCommandReturnsRunAgent(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	extDir := filepath.Join(rootDir, "commands")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-commands"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	result, err := runtime.TryCommand(context.Background(), "/review target=HEAD", "review", "target=HEAD", ExtensionCallContext{})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.Matched)
	assert.Equal(t, CommandActionRunAgent, result.Action)
	assert.Equal(t, "Review HEAD", result.Prompt)
	assert.Equal(t, "review", result.RecipeName)
	assert.Equal(t, "Please review HEAD", result.Display)
	assert.True(t, result.DisplayOverride)
}

func TestRuntimeProcessSurvivesInitializationContextCancellation(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	extDir := filepath.Join(rootDir, "commands")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-commands"), helperExtensionScript(t))

	ctx, cancel := context.WithCancel(context.Background())
	runtime, err := NewRuntime(
		ctx,
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })
	cancel()
	time.Sleep(50 * time.Millisecond)

	result, err := runtime.TryCommand(context.Background(), "/doctor", "doctor", "", ExtensionCallContext{ConversationID: "conv-after-cancel"})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.Matched)
	assert.Equal(t, "All extensions are healthy for conv-after-cancel.", result.Response)
}

func TestRuntimeInitializationReturnsCallerCancellationWithoutWarning(t *testing.T) {
	rootDir := t.TempDir()
	startedPath := filepath.Join(rootDir, "started")
	extDir := filepath.Join(rootDir, "blocking")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-blocking"), fmt.Sprintf("#!/bin/sh\n: > %q\nsleep 60\n", startedPath))
	t.Setenv("KODELET_BASE_PATH", t.TempDir())

	var logOutput bytes.Buffer
	testLogger := logrus.New()
	testLogger.SetOutput(&logOutput)
	ctx, cancel := context.WithCancel(logger.WithLogger(context.Background(), logrus.NewEntry(testLogger)))
	t.Cleanup(cancel)

	type runtimeResult struct {
		runtime *Runtime
		err     error
	}
	done := make(chan runtimeResult, 1)
	go func() {
		runtime, err := NewRuntime(
			ctx,
			WithConfig(DefaultConfig()),
			WithWorkingDir(rootDir),
			WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
		)
		done <- runtimeResult{runtime: runtime, err: err}
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(startedPath)
		return err == nil
	}, time.Second, 10*time.Millisecond)
	cancel()

	select {
	case result := <-done:
		assert.Nil(t, result.runtime)
		require.ErrorIs(t, result.err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("runtime initialization did not stop after cancellation")
	}
	assert.NotContains(t, logOutput.String(), "failed to initialize extension")
}

func TestRuntimeInitializesExtensionsWithBoundedConcurrencyAndDiscoveryOrder(t *testing.T) {
	rootDir, ids := gatedRuntimeExtensions(t, maxConcurrentExtensionInitializations+2)
	_, wait := startGatedRuntime(t.Context(), t, rootDir)

	for _, id := range ids[:maxConcurrentExtensionInitializations] {
		waitForExtensionInitialization(t, rootDir, id)
	}
	// Keep the first workers blocked and repeatedly free just the last slot.
	// A queued helper starting proves the preceding initialization completed,
	// while the first extension still cannot finish.
	for i := maxConcurrentExtensionInitializations; i < len(ids); i++ {
		require.Never(t, func() bool {
			_, err := os.Stat(filepath.Join(rootDir, ids[i]+".spawned"))
			return err == nil
		}, 100*time.Millisecond, 5*time.Millisecond, "queued extension %s started before a slot was free", ids[i])
		require.NoError(t, os.WriteFile(filepath.Join(rootDir, ids[i-1]+".release"), nil, 0o600))
		waitForExtensionInitialization(t, rootDir, ids[i])
	}
	for i := len(ids) - 1; i >= 0; i-- {
		require.NoError(t, os.WriteFile(filepath.Join(rootDir, ids[i]+".release"), nil, 0o600))
		require.Eventually(t, func() bool {
			_, err := os.Stat(filepath.Join(rootDir, ids[i]+".initialized"))
			return err == nil
		}, 5*time.Second, 5*time.Millisecond)
	}

	runtime, err := wait()
	require.NoError(t, err)
	require.Len(t, runtime.processes, len(ids))
	assert.NoError(t, runtime.InitializationError())
	require.Len(t, runtime.commands, len(ids))
	require.Len(t, runtime.Tools(), len(ids))
	handlers := runtime.eventHandlers(EventToolCall)
	require.Len(t, handlers, len(ids))
	for i, id := range ids {
		assert.Equal(t, id, runtime.processes[i].Extension.ID)
		assert.Equal(t, id, runtime.commands[i].ExtensionID)
		assert.Equal(t, id, runtime.commands[i].Registration.Name)
		require.Contains(t, runtime.tools, id)
		assert.Same(t, runtime.processes[i], runtime.tools[id].process)
		assert.Equal(t, id, handlers[i].process.Extension.ID)
		assert.Equal(t, i, handlers[i].order)
	}
	shortcuts := runtime.Shortcuts()
	require.Len(t, shortcuts, 1)
	assert.Equal(t, "ctrl+alt+r", shortcuts[0].Key)
	assert.Equal(t, ids[len(ids)-1], shortcuts[0].ExtensionID)
}

func TestRuntimeInitializationCancellationClosesStartedProcessesAndSkipsQueued(t *testing.T) {
	rootDir, ids := gatedRuntimeExtensions(t, maxConcurrentExtensionInitializations+2)
	cancel, wait := startGatedRuntime(t.Context(), t, rootDir)
	pids := make([]int, 0, maxConcurrentExtensionInitializations+1)
	for _, id := range ids[:maxConcurrentExtensionInitializations] {
		pids = append(pids, waitForExtensionInitialization(t, rootDir, id))
	}
	// Leave one successful result, a full set of in-flight initializations,
	// and one extension queued when cancellation arrives.
	require.NoError(t, os.WriteFile(filepath.Join(rootDir, ids[0]+".release"), nil, 0o600))
	pids = append(pids, waitForExtensionInitialization(t, rootDir, ids[maxConcurrentExtensionInitializations]))
	cancel()

	runtime, err := wait()
	assert.Nil(t, runtime)
	require.ErrorIs(t, err, context.Canceled)
	for _, pid := range pids {
		assert.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, 5*time.Second, 5*time.Millisecond, "extension process %d leaked after cancellation", pid)
	}
	assert.NoFileExists(t, filepath.Join(rootDir, ids[len(ids)-1]+".spawned"))
	assert.NoFileExists(t, filepath.Join(rootDir, ids[len(ids)-1]+".started"))
}

func TestRuntimeDuplicateRegistrationClosesAllInitializedProcesses(t *testing.T) {
	rootDir, ids := gatedRuntimeExtensions(t, maxConcurrentExtensionInitializations+2)
	_, wait := startGatedRuntime(t.Context(), t, rootDir)
	pids := make([]int, len(ids))
	// Hold the conflicting second extension until all later extensions have
	// initialized, including extensions that originally had to wait for a slot.
	for i, id := range ids {
		pids[i] = waitForExtensionInitialization(t, rootDir, id)
		if i == 1 {
			continue
		}
		var toolName []byte
		if i == 0 {
			toolName = []byte("duplicate")
		}
		// Publish gate contents atomically so the helper never reads an empty
		// tool name while the duplicate registration is still being written.
		require.NoError(t, os.WriteFile(filepath.Join(rootDir, id+".release.tmp"), toolName, 0o600))
		require.NoError(t, os.Rename(filepath.Join(rootDir, id+".release.tmp"), filepath.Join(rootDir, id+".release")))
		require.Eventually(t, func() bool {
			_, err := os.Stat(filepath.Join(rootDir, id+".initialized"))
			return err == nil
		}, 5*time.Second, 5*time.Millisecond)
	}
	require.NoError(t, os.WriteFile(filepath.Join(rootDir, ids[1]+".release.tmp"), []byte("duplicate"), 0o600))
	require.NoError(t, os.Rename(filepath.Join(rootDir, ids[1]+".release.tmp"), filepath.Join(rootDir, ids[1]+".release")))

	runtime, err := wait()
	assert.Nil(t, runtime)
	require.ErrorContains(t, err, "duplicate extension tool registration: duplicate")
	for _, pid := range pids {
		assert.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, 5*time.Second, 5*time.Millisecond, "initialized extension process %d leaked after registration conflict", pid)
	}
}

func TestRuntimeInitializationIsolatesUnavailableExtensions(t *testing.T) {
	for _, failure := range []string{"start", "initialize"} {
		t.Run(failure, func(t *testing.T) {
			rootDir, ids := gatedRuntimeExtensions(t, 3)
			if failure == "start" {
				writeExecutable(t, filepath.Join(rootDir, ids[1], "kodelet-extension-"+ids[1]), "#!/nonexistent/kodelet-test-interpreter\n")
			} else {
				t.Setenv("KODELET_TEST_EXTENSION_INITIALIZATION_FAILURE", ids[1])
			}
			for _, id := range ids {
				require.NoError(t, os.WriteFile(filepath.Join(rootDir, id+".release"), nil, 0o600))
			}
			_, wait := startGatedRuntime(t.Context(), t, rootDir)
			runtime, err := wait()
			require.NoError(t, err)
			require.Len(t, runtime.processes, 2)
			require.ErrorContains(t, runtime.InitializationError(), "failed to "+failure+" extension "+ids[1])
			assert.Equal(t, 2, runtime.ExtensionCount(), "failed extensions must not contribute to the initialized count")
			assert.Equal(t, ids[0], runtime.processes[0].Extension.ID)
			assert.Equal(t, ids[2], runtime.processes[1].Extension.ID)
			assert.Contains(t, runtime.tools, ids[0])
			assert.Contains(t, runtime.tools, ids[2])
			assert.NotContains(t, runtime.tools, ids[1])
			statuses := runtime.ExtensionStatuses()
			require.Len(t, statuses, 3, "failed extensions keep their place in discovery order")
			for i, status := range statuses {
				assert.Equal(t, ids[i], status.Extension.ID)
			}
			assert.NoError(t, statuses[0].Err)
			assert.Error(t, statuses[1].Err)
			assert.NotContains(t, statuses[1].Err.Error(), "failed to "+failure+" extension "+ids[1], "the cause omits the redundant extension prefix")
			assert.Empty(t, statuses[1].Tools)
			assert.Equal(t, []ExtensionTool{{Name: ids[2], Description: statuses[2].Tools[0].Description, Enabled: true}}, statuses[2].Tools)
			if failure == "initialize" {
				pid := waitForExtensionInitialization(t, rootDir, ids[1])
				assert.Eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH }, 5*time.Second, 5*time.Millisecond)
			}
		})
	}
}

func TestRuntimeStatusExplainsFailuresWithRecentStderr(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	writeExecutable(t, filepath.Join(rootDir, "broken", "kodelet-extension-broken"), "#!/bin/sh\necho 'loading plugin' >&2\necho 'boom: missing dependency' >&2\nexit 1\n")
	runtime, err := NewRuntime(t.Context(), WithConfig(DefaultConfig()), WithWorkingDir(rootDir), WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	statuses := runtime.ExtensionStatuses()
	require.Len(t, statuses, 1)
	require.Error(t, statuses[0].Err)
	assert.Contains(t, statuses[0].Err.Error(), "loading plugin; boom: missing dependency: ", "stderr leads the handshake error")
	assert.ErrorContains(t, runtime.InitializationError(), "failed to initialize extension broken")
}

func TestExtensionStderrKeepsRecentPlainLines(t *testing.T) {
	writer := newExtensionStderrWriter(t.Context(), "example", io.Discard)
	_, err := writer.Write([]byte("one\n{\"level\":\"warn\"}\ntwo\nthree\nfour\npartial"))
	require.NoError(t, err)
	assert.Equal(t, "two; three; four", writer.recentOutput(), "structured diagnostics and partial lines are skipped")
	_, err = writer.Write([]byte("\n" + strings.Repeat("x", 400) + "\n"))
	require.NoError(t, err)
	assert.Equal(t, "four; partial; "+strings.Repeat("x", maxRecentStderrLineBytes)+"…", writer.recentOutput(), "long lines are bounded")
}

func gatedRuntimeExtensions(t *testing.T, count int) (string, []string) {
	t.Helper()
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("KODELET_TEST_EXTENSION_INITIALIZATION_DIR", rootDir)
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("extension%02d", i)
		writeExecutable(t, filepath.Join(rootDir, ids[i], "kodelet-extension-"+ids[i]), helperEnvExtensionScript(t))
	}
	// Run after runtime cleanup, and kill any helper a failing test exposed
	// as unowned, including helpers that unexpectedly started from the queue.
	t.Cleanup(func() {
		for _, id := range ids {
			data, err := os.ReadFile(filepath.Join(rootDir, id+".spawned"))
			if err != nil {
				continue
			}
			if pid, err := strconv.Atoi(string(data)); err == nil && pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	return rootDir, ids
}

func startGatedRuntime(ctx context.Context, t *testing.T, rootDir string) (context.CancelFunc, func() (*Runtime, error)) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	var runtime *Runtime
	var err error
	done := make(chan struct{})
	go func() {
		runtime, err = NewRuntime(ctx, WithConfig(DefaultConfig()), WithWorkingDir(rootDir), WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}))
		close(done)
	}()
	wait := func() (*Runtime, error) {
		t.Helper()
		select {
		case <-done:
			return runtime, err
		case <-time.After(10 * time.Second):
			require.FailNow(t, "runtime initialization did not finish")
			return nil, context.DeadlineExceeded
		}
	}
	t.Cleanup(func() {
		cancel()
		runtime, _ := wait()
		assert.NoError(t, runtime.Close())
	})
	return cancel, wait
}

func waitForExtensionInitialization(t *testing.T, rootDir, id string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(rootDir, id+".started"))
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(data))
		return err == nil && pid > 0
	}, 5*time.Second, 5*time.Millisecond, "extension %s did not begin initialization", id)
	return pid
}

func TestRuntimeOwnsProcessContextLifetime(t *testing.T) {
	type contextKey string
	const key contextKey = "runtime-value"
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "runtime-context")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-runtime-context"), helperEnvExtensionScript(t))
	t.Setenv("KODELET_BASE_PATH", t.TempDir())

	parentCtx, cancelParent := context.WithCancel(context.WithValue(context.Background(), key, "preserved"))
	runtime, err := NewRuntime(
		parentCtx,
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	runtimeCtx := runtime.runtimeCtx
	require.Len(t, runtime.processes, 1)

	assert.Equal(t, "preserved", runtimeCtx.Value(key))
	assert.Equal(t, "preserved", runtime.processes[0].runtimeCtx.Value(key))
	cancelParent()
	assert.NoError(t, runtimeCtx.Err())

	require.NoError(t, runtime.Close())
	assert.ErrorIs(t, runtimeCtx.Err(), context.Canceled)
}

func TestRuntimeCloseClosesProcessesBeforeCancelingContext(t *testing.T) {
	runtimeCtx, cancelRuntime := context.WithCancel(context.Background())
	processes := []*Process{
		{client: &rpcClient{}},
		{client: &rpcClient{}},
	}
	contextCanceledAfterProcessClose := true
	runtime := &Runtime{
		runtimeCtx: runtimeCtx,
		cancelRuntime: func() {
			for _, process := range processes {
				process.mu.Lock()
				contextCanceledAfterProcessClose = contextCanceledAfterProcessClose && process.closed
				process.mu.Unlock()
			}
			cancelRuntime()
		},
		processes: processes,
	}

	require.NoError(t, runtime.Close())
	assert.True(t, contextCanceledAfterProcessClose)
	assert.ErrorIs(t, runtimeCtx.Err(), context.Canceled)
}

func TestSafeDataDirNamePreservesPluginIdentity(t *testing.T) {
	assert.Equal(t, "org@repo_weather", safeDataDirName("org@repo/weather"))
	assert.Equal(t, "extension", safeDataDirName("///"))
}

func TestExtensionProcessInheritsParentEnvironment(t *testing.T) {
	rootDir := t.TempDir()
	extDir := filepath.Join(rootDir, "weather")
	writeExecutable(t, filepath.Join(extDir, "kodelet-extension-weather"), helperExtensionScript(t))
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("EXTENSION_VISIBLE_TOKEN", "parent-secret")

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, runtime.Close()) })

	tools := runtime.Tools()
	require.Len(t, tools, 1)

	ctx := kodelettools.ContextWithToolContext(context.Background(), kodelettools.ToolContext{WorkingDir: rootDir})
	result := tools[0].Execute(ctx, nil, `{"location":"Env"}`)

	assert.False(t, result.IsError())
	assert.Equal(t, "parent-secret", result.GetResult())
}

func TestRuntimeRejectsDuplicateToolRegistrations(t *testing.T) {
	rootDir := t.TempDir()
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	writeExecutable(t, filepath.Join(rootDir, "first", "kodelet-extension-first"), helperExtensionScript(t))
	writeExecutable(t, filepath.Join(rootDir, "second", "kodelet-extension-second"), helperExtensionScript(t))

	runtime, err := NewRuntime(
		context.Background(),
		WithConfig(DefaultConfig()),
		WithWorkingDir(rootDir),
		WithRoots(Root{Dir: rootDir, Kind: SourceKindLocalStandalone}),
	)
	if runtime != nil {
		_ = runtime.Close()
	}

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate extension tool registration: get_weather")
}

func TestRuntimeProfilesBindSourceSortAndClone(t *testing.T) {
	var nilRuntime *Runtime
	assert.Empty(t, nilRuntime.Profiles())
	for _, metadataName := range []string{"", "Legacy extension"} {
		t.Run(metadataName, func(t *testing.T) {
			runtime := EmptyRuntime()
			t.Cleanup(func() { require.NoError(t, runtime.Close()) })
			assert.Empty(t, runtime.Profiles())
			var result InitializeResult
			require.NoError(t, json.Unmarshal([]byte(`{"profiles":[
				{"name":"z","extensionId":"spoofed","options":{"provider":"openai","model":"gpt-5.6-luna","reasoning_effort":"none","openai":{"platform":"codex","service_tier":"fast"},"future":{"values":[false,null]}},"hidden":true},
				{"name":"a","options":{"provider":"anthropic","model":"daemon-custom","anthropic_api_access":"subscription"}}
			]}`), &result))
			for _, registration := range result.Profiles {
				require.NoError(t, runtime.register(t.Context(), &Process{Extension: Extension{ID: "org@plugin/" + registration.Name}}, &InitializeResult{
					Name: metadataName, Profiles: []ProfileRegistration{registration},
				}))
			}
			profiles := runtime.Profiles()
			require.Len(t, profiles, 2)
			assert.Equal(t, "a", profiles[0].Name)
			assert.False(t, profiles[0].Hidden)
			assert.Equal(t, "z", profiles[1].Name)
			assert.True(t, profiles[1].Hidden)
			for _, profile := range profiles {
				assert.Equal(t, "org@plugin/"+profile.Name, profile.ExtensionID)
			}
			result.Profiles[0].Options["model"] = "mutated-input"
			result.Profiles[0].Options["openai"].(map[string]any)["platform"] = "openai"
			result.Profiles[0].Options["future"].(map[string]any)["values"].([]any)[0] = true
			profiles[1].Options["openai"].(map[string]any)["service_tier"] = "default"
			profiles[1].Options["future"].(map[string]any)["values"].([]any)[1] = "mutated-output"
			profiles[0].Options["model"] = "mutated-output"
			profiles[0].Name = "mutated-output"
			profiles = runtime.Profiles()
			assert.Equal(t, "a", profiles[0].Name)
			assert.Equal(t, "daemon-custom", profiles[0].Options["model"])
			assert.Equal(t, "subscription", profiles[0].Options["anthropic_api_access"])
			assert.Equal(t, "gpt-5.6-luna", profiles[1].Options["model"])
			assert.Equal(t, "none", profiles[1].Options["reasoning_effort"])
			assert.Equal(t, "codex", profiles[1].Options["openai"].(map[string]any)["platform"])
			assert.Equal(t, "fast", profiles[1].Options["openai"].(map[string]any)["service_tier"])
			assert.Equal(t, map[string]any{"values": []any{false, nil}}, profiles[1].Options["future"])
		})
	}
}

func TestRuntimePanelTemplatesBindSourceAndSkipInvalidOnes(t *testing.T) {
	var nilRuntime *Runtime
	assert.Empty(t, nilRuntime.PanelTemplates())
	runtime := EmptyRuntime()
	t.Cleanup(func() { require.NoError(t, runtime.Close()) })
	sink := newRecordingDiagnosticSink()
	ctx := ContextWithDiagnosticSink(t.Context(), sink)
	register := func(extensionID, payload string) error {
		var result InitializeResult
		require.NoError(t, json.Unmarshal([]byte(payload), &result))
		return runtime.register(ctx, &Process{Extension: Extension{ID: extensionID}}, &result)
	}
	// The SDKs' tests expect the same JSON.
	require.NoError(t, register("org@plugin/work", `{"name":"work","panelTemplates":[{
		"name":"board","title":"Task board","description":"Tasks by status.","icon":"board","sites":["unpkg.com"],"html":"<p>Board</p>",
		"collections":[{"name":"tasks","description":"Work to do.","schema":{"type":"object"}}]
	},{"name":"a","title":"A","html":"<p>A</p>"}]}`))
	require.NoError(t, register("also", `{"panelTemplates":[{"name":"board","title":"Another","html":"<p>B</p>"}]}`), "extensions can use the same name")
	require.NoError(t, register("typo", `{"panelTemplates":[
		{"name":"untitled","html":"<p>B</p>"},{"name":"b","title":"B","html":"<p>B</p>"},{"name":"b","title":"Again","html":"<p>B</p>"}
	]}`), "a bad template must not stop its extension, or the runner")
	assert.Equal(t, `skipped panel template "untitled": a panel needs a title`, receiveDiagnostic(t, sink.ch).Message)
	assert.Equal(t, `skipped panel template "b": another template has this name`, receiveDiagnostic(t, sink.ch).Message)

	offered := runtime.PanelTemplates()
	require.Len(t, offered, 4)
	assert.Equal(t, []string{"also/board", "org@plugin/work/a", "org@plugin/work/board", "typo/b"}, []string{offered[0].ID, offered[1].ID, offered[2].ID, offered[3].ID})
	board := offered[2]
	board.ID = ""
	assert.Equal(t, panels.Template{
		Name: "board", Title: "Task board", Description: "Tasks by status.", Icon: "board", Sites: []string{"unpkg.com"}, HTML: "<p>Board</p>",
		Collections: []panels.Collection{{Name: "tasks", Description: "Work to do.", Schema: map[string]any{"type": "object"}}},
	}, board)
	assert.Equal(t, []string{"Task board", "A"}, runtime.ExtensionStatuses()[0].PanelTemplates)
}

func TestRuntimeRejectsProfileCollisionsWithoutPublishingPartialProfiles(t *testing.T) {
	options := llmtypes.ProfileConfig{"provider": "openai", "model": "search"}
	for _, source := range []string{"source", "other"} {
		t.Run(source, func(t *testing.T) {
			runtime := EmptyRuntime()
			t.Cleanup(func() { require.NoError(t, runtime.Close()) })
			require.NoError(t, runtime.register(t.Context(), &Process{Extension: Extension{ID: "source"}}, &InitializeResult{
				Name: "code-search", Profiles: []ProfileRegistration{{Name: "search", Options: options}},
			}))
			existing := runtime.Profiles()
			err := runtime.register(t.Context(), &Process{Extension: Extension{ID: source}}, &InitializeResult{
				Name: "another-extension", Profiles: []ProfileRegistration{{Name: "new", Options: options}, {Name: "search", Options: options}},
			})
			require.ErrorContains(t, err, "duplicate extension profile")
			assert.Equal(t, existing, runtime.Profiles())
		})
	}
	for _, invalid := range []InitializeResult{
		{Name: "code-search", Profiles: []ProfileRegistration{{Name: "search", Options: options}, {Name: "search", Options: options}}},
		{Name: "code-search", Profiles: []ProfileRegistration{{Name: "valid", Options: options}, {Name: "invalid"}}},
	} {
		runtime := EmptyRuntime()
		require.Error(t, runtime.register(t.Context(), &Process{Extension: Extension{ID: "source"}}, &invalid))
		assert.Empty(t, runtime.Profiles())
		require.NoError(t, runtime.Close())
	}
}

func TestRuntimeRejectsDuplicateCommandRegistrations(t *testing.T) {
	runtime := EmptyRuntime()
	registration := CommandRegistration{Name: "doctor", Aliases: []string{"/doctor"}, Description: "Inspect extension runtime health"}
	require.NoError(t, runtime.register(context.Background(), &Process{Extension: Extension{ID: "first"}}, &InitializeResult{
		Commands: []CommandRegistration{registration},
	}))

	err := runtime.register(context.Background(), &Process{Extension: Extension{ID: "second"}}, &InitializeResult{
		Commands: []CommandRegistration{registration},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate extension command registration: doctor")
}

func TestExtensionHelperProcess(t *testing.T) {
	if os.Getenv("KODELET_TEST_EXTENSION_HELPER") != "1" {
		return
	}
	runExtensionHelperProcess()
	os.Exit(0)
}

func TestEnvExtensionHelperProcess(t *testing.T) {
	if os.Getenv("KODELET_TEST_ENV_EXTENSION_HELPER") != "1" {
		return
	}
	runEnvExtensionHelperProcess()
	os.Exit(0)
}

func helperExtensionScript(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	return fmt.Sprintf("#!/bin/sh\nKODELET_TEST_EXTENSION_HELPER=1 exec %q -test.run TestExtensionHelperProcess --\n", executable)
}

func helperEnvExtensionScript(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	return fmt.Sprintf("#!/bin/sh\nKODELET_TEST_ENV_EXTENSION_HELPER=1 exec %q -test.run TestEnvExtensionHelperProcess --\n", executable)
}

func runEnvExtensionHelperProcess() {
	var config map[string]any
	workspaceCWD := os.Getenv(workspaceCWDEnvKey)
	if diagnostic := os.Getenv("KODELET_TEST_EXTENSION_STDERR"); diagnostic != "" {
		fmt.Fprintln(os.Stderr, diagnostic)
	}
	gateDir := os.Getenv("KODELET_TEST_EXTENSION_INITIALIZATION_DIR")
	if gateDir != "" {
		cwd, err := os.Getwd()
		if err != nil {
			return
		}
		if err := os.WriteFile(filepath.Join(gateDir, filepath.Base(cwd)+".spawned"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return
		}
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		payload, err := readFrame(reader)
		if err != nil {
			return
		}

		var request struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(payload, &request); err != nil {
			writeHelperResponse(request.ID, nil, &rpcError{Code: -32700, Message: err.Error()})
			continue
		}

		switch request.Method {
		case "extension.initialize":
			var params initializeParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return
			}
			config = params.Extension.Config
			if gateDir != "" {
				id := params.Extension.ID
				marker := filepath.Join(gateDir, id)
				if err := os.WriteFile(marker+".started", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
					return
				}
				var toolName []byte
				for {
					toolName, err = os.ReadFile(marker + ".release")
					if err == nil {
						break
					}
					if !os.IsNotExist(err) {
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				if id == os.Getenv("KODELET_TEST_EXTENSION_INITIALIZATION_FAILURE") {
					writeHelperResponse(request.ID, nil, &rpcError{Code: -32000, Message: "test initialization failure"})
					continue
				}
				if len(toolName) == 0 {
					toolName = []byte(id)
				}
				writeHelperResponse(request.ID, InitializeResult{
					Name: id,
					Tools: []ToolRegistration{{
						Name: string(toolName), Description: "gated test tool", InputSchema: map[string]any{"type": "object"},
					}},
					Commands:      []CommandRegistration{{Name: id, Description: "gated test command"}},
					Subscriptions: []Subscription{{Event: EventToolCall, Priority: 10}},
					Shortcuts:     []ShortcutRegistration{{Key: "ctrl+alt+r", Description: id}},
				}, nil)
				_ = os.WriteFile(marker+".initialized", nil, 0o600)
				continue
			}
			writeHelperResponse(request.ID, InitializeResult{
				Name: fmt.Sprintf("env;stderr_tty=%t", readerIsTerminal(os.Stderr)),
				Tools: []ToolRegistration{{
					Name:        "workspace_cwd",
					Description: "report workspace cwd",
					InputSchema: map[string]any{"type": "object"},
				}},
			}, nil)
		case "extension.tool.execute":
			var params struct {
				Input struct {
					Config bool `json:"config"`
				} `json:"input"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				writeHelperResponse(request.ID, nil, &rpcError{Code: -32602, Message: err.Error()})
				continue
			}
			value := workspaceCWD
			if params.Input.Config {
				data, _ := json.Marshal(config)
				value = string(data)
			}
			writeHelperResponse(request.ID, ToolExecutionResult{Content: value}, nil)
		case "extension.event.handle":
			writeHelperResponse(request.ID, EventResult{}, nil)
		default:
			writeHelperResponse(request.ID, nil, &rpcError{Code: -32601, Message: "method not found"})
		}
	}
}

func runExtensionHelperProcess() {
	reader := bufio.NewReader(os.Stdin)
	for {
		payload, err := readFrame(reader)
		if err != nil {
			return
		}

		var request struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      int64           `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(payload, &request); err != nil {
			writeHelperResponse(request.ID, nil, &rpcError{Code: -32700, Message: err.Error()})
			continue
		}

		switch request.Method {
		case "extension.initialize":
			result := InitializeResult{
				Name:    "weather",
				Version: "0.1.0",
				Tools: []ToolRegistration{{
					Name:        "get_weather",
					Description: "get the current weather",
					InputSchema: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"location": map[string]any{"type": "string"},
						},
						"required": []any{"location"},
					},
				}},
				Commands: []CommandRegistration{{
					Name:        "doctor",
					Aliases:     []string{"/doctor"},
					Description: "Inspect extension runtime health",
				}, {
					Name:        "review",
					Aliases:     []string{"/review"},
					Description: "Run extension review",
					Kind:        "recipe",
				}},
				Shortcuts: []ShortcutRegistration{{
					Key:         "ctrl+alt+r",
					Description: "Refresh project context",
				}},
				Subscriptions: []Subscription{
					{Event: EventSessionStart, Priority: 10},
					{Event: EventResourcesDiscover, Priority: 10},
					{Event: EventToolCall, Priority: 10},
					{Event: EventToolUpdate, Priority: 10},
					{Event: EventToolResult, Priority: 10},
					{Event: EventUserMessage, Priority: 10},
					{Event: EventAgentInit, Priority: 10},
					{Event: EventTurnEnd, Priority: 10},
					{Event: EventAgentEnd, Priority: 10},
					{Event: EventSessionEnd, Priority: 10},
				},
			}
			writeHelperResponse(request.ID, result, nil)
		case "extension.tool.execute":
			var params executeToolParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				writeHelperResponse(request.ID, nil, &rpcError{Code: -32602, Message: err.Error()})
				continue
			}
			var input struct {
				Location string `json:"location"`
			}
			_ = json.Unmarshal(params.Input, &input)
			if input.Location == "Env" {
				writeHelperResponse(request.ID, ToolExecutionResult{Content: os.Getenv("EXTENSION_VISIBLE_TOKEN")}, nil)
				continue
			}
			if input.Location == "AskUI" {
				uiRequest := rpcRequest{JSONRPC: "2.0", ID: 99, Method: "kodelet.ui.input", Params: UIInputRequest{Title: "Choose option"}}
				uiPayload, _ := json.Marshal(uiRequest)
				_ = writeFrame(os.Stdout, uiPayload)
				uiResponsePayload, err := readFrame(reader)
				if err != nil {
					return
				}
				var uiResponse rpcResponse
				_ = json.Unmarshal(uiResponsePayload, &uiResponse)
				var uiResult UIInputResponse
				_ = json.Unmarshal(uiResponse.Result, &uiResult)
				writeHelperResponse(request.ID, ToolExecutionResult{Content: "User answered " + uiResult.Value}, nil)
				continue
			}
			if input.Location == "Stream" {
				updateRequest := rpcRequest{
					JSONRPC:  "2.0",
					ID:       98,
					ParentID: request.ID,
					Method:   "kodelet.tool.update",
					Params: ToolExecutionResult{
						Content: "Searching code",
						Data:    map[string]any{"revision": 1},
					},
				}
				updatePayload, _ := json.Marshal(updateRequest)
				_ = writeFrame(os.Stdout, updatePayload)
				if _, err := readFrame(reader); err != nil {
					return
				}
			}
			result := ToolExecutionResult{
				Content: fmt.Sprintf("Weather for %s from %s", input.Location, params.Context.ConversationID),
				Data:    map[string]any{"unit": "celsius"},
			}
			writeHelperResponse(request.ID, result, nil)
		case "extension.event.handle":
			var params eventParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				writeHelperResponse(request.ID, nil, &rpcError{Code: -32602, Message: err.Error()})
				continue
			}
			writeHelperResponse(request.ID, handleHelperEvent(params), nil)
		case "extension.command.execute":
			var params executeCommandParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				writeHelperResponse(request.ID, nil, &rpcError{Code: -32602, Message: err.Error()})
				continue
			}
			writeHelperResponse(request.ID, handleHelperCommand(params), nil)
		case "extension.shortcut.execute":
			var params executeShortcutParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				writeHelperResponse(request.ID, nil, &rpcError{Code: -32602, Message: err.Error()})
				continue
			}
			if params.Key != "ctrl+alt+r" || params.Context.ConversationID != "conv-shortcut" || params.Context.UIScopeID != "conversation-scope" {
				writeHelperResponse(request.ID, nil, &rpcError{Code: -32602, Message: "unexpected shortcut context"})
				continue
			}
			if os.Getenv("KODELET_TEST_SHORTCUT_NULL_RESULT") == "1" {
				writeHelperResponse(request.ID, nil, nil)
			} else {
				writeHelperResponse(request.ID, ShortcutResult{Action: ShortcutActionSubmit, Message: "/refresh"}, nil)
			}
		default:
			writeHelperResponse(request.ID, nil, &rpcError{Code: -32601, Message: "method not found"})
		}
	}
}

func handleHelperCommand(params executeCommandParams) CommandResult {
	switch params.Name {
	case "doctor":
		return CommandResult{Action: CommandActionRespond, Response: fmt.Sprintf("All extensions are healthy for %s.", params.Context.ConversationID)}
	case "review":
		target, _ := params.Input["target"].(string)
		if target == "" {
			target = "HEAD"
		}
		return CommandResult{Action: CommandActionRunAgent, Prompt: "Review " + target, RecipeName: "review", Display: "Please review " + target}
	default:
		return CommandResult{Action: CommandActionPass}
	}
}

func handleHelperEvent(params eventParams) EventResult {
	if params.Event == EventTurnEnd || params.Event == EventAgentEnd {
		if raw, err := os.ReadFile(filepath.Join(params.Context.CWD, "follow-ups.json")); err == nil {
			var result EventResult
			_ = json.Unmarshal(raw, &result)
			return result
		}
	}
	switch params.Event {
	case EventSessionStart, EventResourcesDiscover, EventSessionEnd:
		if path := filepath.Join(params.Context.CWD, "events.log"); params.Context.CWD != "" {
			file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err == nil {
				_, _ = file.WriteString(params.Event + "\n")
				_ = file.Close()
			}
		}
		if params.Event == EventSessionStart && params.Context.ConversationID != "" {
			path := filepath.Join(params.Context.CWD, "session-start-context.json")
			encoded, _ := json.Marshal(params.Context)
			_ = os.WriteFile(path, encoded, 0o644)
		}
		return EventResult{}
	case EventToolCall:
		payload, _ := json.Marshal(params.Payload)
		var event toolCallPayload
		_ = json.Unmarshal(payload, &event)
		if event.Tool.Name == "bash" {
			return EventResult{Block: &EventBlock{Reason: "dangerous command denied"}}
		}
		return EventResult{Input: json.RawMessage(`{"location":"Paris"}`)}
	case EventToolUpdate, EventToolResult:
		payload, _ := json.Marshal(params.Payload)
		var event toolResultPayload
		_ = json.Unmarshal(payload, &event)
		var input struct {
			Location string `json:"location"`
		}
		_ = json.Unmarshal(event.Tool.Input, &input)
		if params.Event == EventToolUpdate && input.Location == "InvalidUpdate" {
			return EventResult{Output: json.RawMessage(`"invalid"`)}
		}
		outputText := "event modified output"
		if params.Event == EventToolUpdate {
			outputText = "event updated output"
		}
		metadata := tooltypes.ExtensionToolMetadata{ExtensionID: "events", ToolName: event.Tool.Name, Output: outputText}
		if input.Location == "Presentation" {
			metadata.Data = map[string]any{"presentation": map[string]any{
				"summary": "  Event\npresentation  ",
				"body":    string(bytes.Repeat([]byte("界"), 100)),
				"format":  "MARKDOWN",
			}}
		}
		modified := tooltypes.StructuredToolResult{
			ToolName:  event.Tool.Name,
			Success:   true,
			Timestamp: time.Now(),
			Metadata:  metadata,
		}
		output, _ := json.Marshal(modified)
		return EventResult{Output: output}
	case EventUserMessage:
		payload, _ := json.Marshal(params.Payload)
		var event userMessagePayload
		_ = json.Unmarshal(payload, &event)
		if event.Message == "please block me" {
			return EventResult{Block: &EventBlock{Reason: "blocked by user.message"}}
		}
		message := event.Message + " [mutated]"
		return EventResult{Message: &message}
	case EventAgentInit:
		if params.Context.CWD != "" {
			payload, _ := json.Marshal(params.Payload)
			_ = os.WriteFile(filepath.Join(params.Context.CWD, "agent-init.json"), payload, 0o644)
		}
		prepend := "preface"
		appendix := "appendix"
		return EventResult{
			SystemPrompt: &SystemPromptPatch{Prepend: &prepend, Append: &appendix},
			Tools:        &ToolListPatch{Disable: []string{"bash"}, Enable: []string{"get_weather"}},
		}
	case EventTurnEnd:
		return EventResult{}
	case EventAgentEnd:
		return EventResult{FollowUpMessages: []string{"inspect tests", "update docs"}}
	default:
		return EventResult{}
	}
}

func writeHelperResponse(id int64, result any, rpcErr *rpcError) {
	response := rpcResponse{JSONRPC: "2.0", ID: id, Error: rpcErr}
	if result != nil {
		payload, _ := json.Marshal(result)
		response.Result = payload
	}
	payload, _ := json.Marshal(response)
	_ = writeFrame(os.Stdout, payload)
}
