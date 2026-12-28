package chat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/agentenv"
	convtypes "github.com/jingkaihe/kodelet/pkg/types/conversations"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionRequest(t *testing.T) {
	for _, invalid := range []string{
		`null`, `[]`, `{}`, `{"instructions":123}`, `{"instructions":" "}`,
		`{"instructions":"first","instructions":"second"}`, `{"instructions":"x","model":"other"}`,
		`{"instructions":"x","noTools":null}`, `{"instructions":"x","allowedTools":null}`,
		`{"instructions":"x","metadata":null}`, `{"metadata":{"ui":null}}`,
		`{"metadata":{"ui":{}}}`, `{"metadata":{"ui":true}}`,
		`{"allowedTools":[null]}`, `{"noTools":"true"}`, `{"allowedTools":"bash"}`,
	} {
		request := ChatRequest{Message: "unchanged"}
		err := json.Unmarshal([]byte(`{"message":"test","session":`+invalid+`}`), &request)
		require.Error(t, err, invalid)
		assert.Equal(t, ChatRequest{Message: "unchanged"}, request)
	}
	for _, valid := range []string{
		`{"instructions":"one"}`, `{"metadata":{"ui.label":"hints"}}`,
		`{"noTools":false}`, `{"allowedTools":[]}`, `{"allowedTools":["file_read"]}`,
	} {
		var request ChatRequest
		input := `{"message":"test","session":` + valid + `}`
		require.NoError(t, json.Unmarshal([]byte(input), &request))
		encoded, err := json.Marshal(request)
		require.NoError(t, err)
		assert.JSONEq(t, input, string(encoded))
	}
}

func TestSessionToolCeiling(t *testing.T) {
	base := llmtypes.Config{Provider: "openai", Model: "gpt-4.1", WeakModel: "small", AllowedTools: []string{"file_read", "bash"}}
	for _, tc := range []struct {
		name    string
		session convtypes.Session
		options llmtypes.ExecutionOptions
		read    bool
	}{
		{
			"host and turn",
			convtypes.Session{AllowedTools: []string{"file_read", "file_write"}},
			llmtypes.ExecutionOptions{AllowedTools: new([]string{"file_read", "bash", "file_write"})},
			true,
		},
		{"no tools", convtypes.Session{NoTools: new(true)}, llmtypes.ExecutionOptions{NoTools: new(false)}, false},
		{"deny all", convtypes.Session{AllowedTools: []string{}}, llmtypes.ExecutionOptions{}, false},
		{"per-turn denial", convtypes.Session{NoTools: new(false)}, llmtypes.ExecutionOptions{NoTools: new(true)}, false},
		{"disjoint", convtypes.Session{AllowedTools: []string{"file_read"}}, llmtypes.ExecutionOptions{AllowedTools: new([]string{"bash"})}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.options.MaxTurns, tc.options.UseWeakModel = new(2), new(true)
			request := ChatRequest{Session: &tc.session, Options: &tc.options}
			config, err := ResolveExecutionOptions(t.Context(), nil, request, base)
			require.NoError(t, err)
			want := llmtypes.MessageOpt{PromptCache: true, NoToolUse: !tc.read, MaxTurns: 2, UseWeakModel: true}
			assert.Equal(t, want, executionMessageOpt(config.ExecutionOptions))
			runner := config.RunnerOptions()
			assert.Nil(t, runner.MaxTurns)
			assert.Nil(t, runner.UseWeakModel)
			for _, policy := range []*llmtypes.ExecutionOptions{runner, config.ExecutionOptions} {
				assert.Equal(t, tc.read, policy.ToolAllowed("file_read"))
				assert.False(t, policy.ToolAllowed("file_write"))
				assert.False(t, policy.ToolAllowed("bash"))
			}
		})
	}
}

func TestSessionSurvivesColdChatResume(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "test-key")
	original := viper.AllSettings()
	viper.Reset()
	t.Cleanup(func() {
		viper.Reset()
		require.NoError(t, viper.MergeConfigMap(original))
	})
	viper.Set("profiles.work", map[string]any{"provider": "openai", "model": "gpt-4.1"})
	viper.Set("profile", "work")
	storage := openTestStorage(t)
	environment := &directCommandEnvironment{
		manifest: agentenv.Manifest{WorkingDirectory: "/runner/project"},
		result:   agentenv.CommandResult{Matched: true, Action: agentenv.CommandActionRespond, Response: "done"},
	}
	resolver := &recordingEnvironmentResolver{environment: environment}
	runner := NewExecutor("", storage)
	runner.SetEnvironmentResolver(resolver)
	t.Cleanup(func() { require.NoError(t, runner.Close()) })
	session := &convtypes.Session{
		Instructions: "Explain <literally> {{.cwd}}.",
		Metadata:     map[string]string{"runner_id": "ui-only", "ui.label": "one"},
		AllowedTools: []string{"file_read"},
	}
	req := ChatRequest{ConversationID: "session-test", RunnerID: "runner", Message: "inspect", Session: session}
	run := func() error {
		_, err := runner.Run(t.Context(), req, &recordingChatSink{})
		return err
	}
	load := func(ctx context.Context) convtypes.ConversationRecord {
		t.Helper()
		record, err := storage.Conversations.Load(ctx, req.ConversationID)
		require.NoError(t, err)
		saved, err := convtypes.SessionFromMetadata(record.Metadata)
		require.NoError(t, err)
		assert.Equal(t, session, saved)
		return record
	}
	environment.beforeCommand = func(ctx context.Context) error {
		checkpoint := agentenv.RunCheckpointFromContext(ctx)
		require.NotNil(t, checkpoint)
		require.NoError(t, checkpoint(ctx, "/runner/project"))
		load(ctx) // The first checkpoint must already carry the session.
		return nil
	}
	require.NoError(t, run())
	environment.beforeCommand = nil
	require.NoError(t, runner.CloseConversation(req.ConversationID))
	require.NoError(t, run(), "identical retry after eviction")
	req.Session = &convtypes.Session{AllowedTools: []string{"bash"}}
	require.ErrorContains(t, run(), "cannot be assigned or changed")
	require.NoError(t, runner.CloseConversation(req.ConversationID))
	req.Session = nil
	req.Options = &llmtypes.ExecutionOptions{AllowedTools: new([]string{"bash"})}
	require.NoError(t, run())
	assert.True(t, resolver.config.RunnerOptions().ToolsDisabled())
	req.Options = nil
	require.NoError(t, run())
	assert.Equal(t, &[]string{"file_read"}, resolver.config.RunnerOptions().AllowedTools)
	assert.Equal(t, &[]string{"file_read"}, runner.sessions[req.ConversationID].thread.GetConfig().ExecutionOptions.AllowedTools)
	record := load(t.Context())
	assert.Equal(t, "runner", record.Metadata[RunnerIDMetadataKey])
	assert.Equal(t, "inspect", record.Summary)
	assert.NotContains(t, string(record.RawMessages), "Explain")
}
