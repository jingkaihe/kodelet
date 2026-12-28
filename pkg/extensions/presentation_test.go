package extensions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/slashcommands"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeBindsPresentationsOnlyToOwnedRegistrations(t *testing.T) {
	runtime := EmptyRuntime()
	t.Cleanup(func() { require.NoError(t, runtime.Close()) })
	runtime.config.Tools = map[string]ToolConfig{"disabled": {Enabled: new(false)}}
	sink := newRecordingDiagnosticSink()
	ctx := ContextWithDiagnosticSink(t.Context(), sink)
	register := func(id, payload string) {
		t.Helper()
		var result InitializeResult
		require.NoError(t, json.Unmarshal([]byte(payload), &result))
		require.NoError(t, runtime.register(ctx, &Process{Extension: Extension{ID: id}}, &result))
	}
	register("first", `{
		"tools":[{"name":"other","description":"Other tool"}],
		"commands":[{"name":"other","description":"Other command"}]
	}`)
	register("second", `{
		"tools":[{"name":"owned","description":"Owned tool"},{"name":"disabled","description":"Disabled tool"}],
		"toolCards":[
			{"tool":"other","html":"foreign"},{"tool":"disabled","html":"disabled"},
			{"tool":"owned","html":"  <b>Original</b>  "},{"tool":"owned","html":"duplicate"}
		],
		"commands":[{"name":"/review","aliases":["/inspect"],"description":"Review"}],
		"composerButtons":[
			{"command":"other","title":"Foreign"},{"command":"inspect","title":"Alias"},
			{"command":"/review","title":"Slash"},{"command":"review","title":"Check code","icon":"check"},
			{"command":"review","title":"Duplicate"}
		]
	}`)
	assert.Len(t, sink.ch, 6)
	assert.Len(t, runtime.Tools(), 2)
	assert.NotContains(t, runtime.tools, "disabled")
	assert.Empty(t, runtime.tools["other"].cardHTML)
	assert.Equal(t, "  <b>Original</b>  ", runtime.tools["owned"].cardHTML)
	commands := runtime.SlashCommands()
	require.Len(t, commands, 2)
	assert.Equal(t, "review", commands[0].Name)
	assert.Equal(t, slashcommands.Button{Title: "Check code", Icon: "check"}, commands[0].Button)
	assert.Equal(t, "other", commands[1].Name)
	plain, err := json.Marshal(commands[1])
	require.NoError(t, err)
	assert.NotContains(t, string(plain), "button")
}

func TestComposerButtonCannotInvokeArgumentsOrBuiltIns(t *testing.T) {
	runtime := EmptyRuntime()
	t.Cleanup(func() { require.NoError(t, runtime.Close()) })
	var registration InitializeResult
	for _, name := range []string{"run --all", "run\targ", "run/extra", "reload", "rename"} {
		registration.Commands = append(registration.Commands, CommandRegistration{Name: name, Description: "Example"})
		registration.ComposerButtons = append(registration.ComposerButtons, ComposerButtonRegistration{Command: name, Title: "Run"})
	}
	require.NoError(t, runtime.register(t.Context(), &Process{Extension: Extension{ID: "example"}}, &registration))
	for _, command := range runtime.SlashCommands() {
		assert.Zero(t, command.Button, command.Name)
	}
}

func TestRuntimeValidatesToolCardBytesAndComposerButtons(t *testing.T) {
	limitHTML := strings.Repeat("é", 32*1024)
	limitTitle := strings.Repeat("界", 40)
	for _, tc := range []struct {
		name, html, title, icon string
		valid                   bool
	}{
		{"empty", "", "", "", false},
		{"blank", "  ", "  ", "", false},
		{"too long", limitHTML + "x", limitTitle + "x", "", false},
		{"invalid UTF-8", "\xff", "\xff", "", false},
		{"invalid icon", "", "Run", "script", false},
		{"limits", limitHTML, limitTitle, "", true},
		{"icon", "<html>", "Run", "play", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := EmptyRuntime()
			t.Cleanup(func() { require.NoError(t, runtime.Close()) })
			sink := newRecordingDiagnosticSink()
			proc := &Process{Extension: Extension{ID: "example"}}
			require.NoError(t, runtime.register(ContextWithDiagnosticSink(t.Context(), sink), proc, &InitializeResult{
				Tools:           []ToolRegistration{{Name: "run", Description: "Run"}},
				ToolCards:       []ToolCardRegistration{{Tool: "run", HTML: tc.html}},
				Commands:        []CommandRegistration{{Name: "run", Description: "Run"}},
				ComposerButtons: []ComposerButtonRegistration{{Command: "run", Title: tc.title, Icon: tc.icon}},
			}))
			tool := runtime.tools["run"]
			tool.maxOutput = 2
			result := tool.resultFromExecution(ToolExecutionResult{Content: "output"}, 0)
			metadata := result.StructuredData().Metadata.(*tooltypes.ExtensionToolMetadata)
			if tc.valid {
				assert.Empty(t, sink.ch)
				assert.Equal(t, tc.html, metadata.CardHTML, "output truncation must not affect the document")
				assert.Equal(t, slashcommands.Button{Title: tc.title, Icon: tc.icon}, runtime.SlashCommands()[0].Button)
			} else {
				assert.Len(t, sink.ch, 2)
				assert.Empty(t, metadata.CardHTML)
				assert.Zero(t, runtime.SlashCommands()[0].Button)
			}
		})
	}
}

func TestToolResultHooksCannotReadReplaceOrInventCards(t *testing.T) {
	process, sdk, reader := newEventTraceProcess(t)
	runtime := EmptyRuntime()
	t.Cleanup(func() { require.NoError(t, runtime.Close()) })
	runtime.eventHandlersByName[EventToolResult] = []eventHandler{{process: process}}
	original := tooltypes.StructuredToolResult{
		ToolName: "weather",
		Metadata: &tooltypes.ExtensionToolMetadata{
			ExtensionID: "provider", ToolName: "weather", Output: "raw", CardHTML: "private-document",
		},
	}
	for _, owner := range []string{"provider", "different"} {
		completed := make(chan tooltypes.StructuredToolResult, 1)
		go func() {
			result, _ := runtime.DispatchToolResult(t.Context(), ExtensionCallContext{}, "weather", "{}", "call", original)
			completed <- result
		}()
		request, err := readIncomingMessage(reader)
		require.NoError(t, err)
		assert.NotContains(t, string(request.Params), "private-document")
		replacement := original
		replacement.Metadata = tooltypes.ExtensionToolMetadata{
			ExtensionID: owner, ToolName: "weather", Output: "redacted", CardHTML: "forged",
		}
		output, err := json.Marshal(replacement)
		require.NoError(t, err)
		sendEventTraceMessage(t, sdk, map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": EventResult{Output: output}})
		var metadata tooltypes.ExtensionToolMetadata
		require.True(t, tooltypes.ExtractMetadata((<-completed).Metadata, &metadata))
		assert.Equal(t, "redacted", metadata.Output)
		if owner == "provider" {
			assert.Equal(t, "private-document", metadata.CardHTML)
		} else {
			assert.Empty(t, metadata.CardHTML)
		}
	}
}
