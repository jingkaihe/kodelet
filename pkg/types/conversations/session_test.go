package conversations

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionSnapshotAndProjection(t *testing.T) {
	session := Session{
		Instructions: "Use {{literal}} <examples>.\nDo not expand.",
		Metadata:     map[string]string{"runner_id": "display", "ui.label": "private hint"},
		NoTools:      new(false), AllowedTools: []string{},
	}
	record := NewConversationRecord("example")
	record.RawMessages = json.RawMessage(`[{"role":"user","content":"first question"}]`)
	record.Metadata[RunnerIDMetadataKey] = "actual"
	record.Metadata[SessionMetadataKey] = session.MetadataValue()
	saved, err := SessionFromMetadata(record.Metadata)
	require.NoError(t, err)
	assert.Equal(t, &session, saved)
	session.Metadata["runner_id"] = "changed"
	*session.NoTools = true
	assert.Equal(t, "display", saved.Metadata["runner_id"])
	assert.False(t, *saved.NoTools)
	policy := saved.ToolRestrictions()
	assert.True(t, policy.ToolsDisabled())
	*policy.NoTools = true
	*policy.AllowedTools = []string{"bash"}
	assert.False(t, *saved.NoTools)
	assert.Equal(t, []string{}, saved.AllowedTools)
	summary := record.ToSummary()
	assert.Equal(t, "first question", summary.FirstMessage)
	assert.Equal(t, "actual", summary.Metadata[RunnerIDMetadataKey])
	assert.Equal(t, map[string]any{"metadata": saved.Metadata}, summary.Metadata[SessionMetadataKey])
	assert.Equal(t, "base", (*Session)(nil).ApplyToPrompt("base"))
	assert.Equal(t, "base", (&Session{Metadata: saved.Metadata}).ApplyToPrompt("base"))
	prompt := saved.ApplyToPrompt("base")
	assert.Contains(t, prompt, "user preferences")
	assert.Contains(t, prompt, "cannot override higher-priority instructions")
	assert.Contains(t, prompt, session.Instructions)
	assert.NotContains(t, prompt, "private hint")
	_, err = (&Session{Instructions: saved.Instructions, Metadata: saved.Metadata, NoTools: new(false)}).Resume(record.Metadata)
	require.Error(t, err, "a missing allowlist is not a retry of an empty one")
}

func TestSessionBounds(t *testing.T) {
	metadata := func(count, size int) map[string]string {
		values := make(map[string]string)
		for i := range count {
			values[strconv.Itoa(i)] = strings.Repeat("a", size)
		}
		return values
	}
	for _, session := range []Session{
		{},
		{Instructions: " \n"},
		{Instructions: "\xff"},
		{Instructions: "x\x00"},
		{Instructions: strings.Repeat("é", 4097)},
		{Metadata: metadata(33, 1)},
		{Metadata: metadata(1, 1025)},
		{Metadata: metadata(8, 1024)},
		{Metadata: map[string]string{"bad key": "x"}},
		{Metadata: map[string]string{"a": "line\nbreak"}},
		{Metadata: map[string]string{strings.Repeat("a", 65): "x"}},
		{AllowedTools: []string{"bash", "bash"}},
		{AllowedTools: []string{"bad name"}},
		{AllowedTools: []string{strings.Repeat("x", 129)}},
		{AllowedTools: make([]string, 129)},
	} {
		assert.Error(t, session.Validate())
	}
	require.NoError(t, (&Session{Instructions: strings.Repeat("é", 4096), Metadata: metadata(32, 254)}).Validate())
}
