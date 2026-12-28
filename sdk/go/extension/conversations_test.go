package extension_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/jingkaihe/kodelet/sdk/go/extension/extensiontest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDaemonExtensionQueriesConversations(t *testing.T) {
	ext := extension.New(extension.Metadata{Name: "central"})
	ext.SetMetadata(extension.Metadata{Host: extension.HostDaemon})
	extension.RegisterTool(ext, extension.Tool[struct{}]{
		Name: "ask", Description: "Ask.",
		Execute: func(ctx context.Context, _ struct{}, tc *extension.ToolContext) (extension.ToolResult, error) {
			result, err := tc.QueryConversations(ctx, " SELECT 1 ", extension.QueryConversationsOptions{MaxRows: 2, MaxCellChars: 3})
			if err != nil {
				return extension.ToolResult{}, err
			}
			return extension.ToolResult{Content: result.Rows[0][0].(string) + " for " + tc.RunnerID}, nil
		},
	})
	reply := `{"columns":["a"],"rows":[["one"]]}`
	h := extensiontest.New(ext, &extensiontest.Options{Host: func(_ context.Context, call extensiontest.HostCall) (any, error) {
		var params map[string]any
		require.NoError(t, call.DecodeParams(&params))
		assert.Equal(t, map[string]any{"sql": "SELECT 1", "maxRows": 2.0, "maxCellChars": 3.0}, params)
		return json.RawMessage(reply), nil
	}})
	defer h.Close()
	params := extensiontest.DefaultInitializeParams()
	params.Capabilities = map[string]any{"conversations": map[string]any{"query": true}}
	initialized, err := h.Initialize(t.Context(), &params)
	require.NoError(t, err)
	assert.Equal(t, extension.HostDaemon, initialized.Host)
	result, err := h.ExecuteTool(t.Context(), "ask", map[string]any{}, extensiontest.WithCall(extension.CallInfo{RunnerID: "runner-7"}))
	require.NoError(t, err)
	assert.Equal(t, "one for runner-7", result.Content)
	reply = `{}`
	_, err = h.ExecuteTool(t.Context(), "ask", map[string]any{})
	require.ErrorContains(t, err, "invalid conversation query response")

	runner := extensiontest.New(ext, nil)
	defer runner.Close()
	_, err = runner.ExecuteTool(t.Context(), "ask", map[string]any{})
	require.ErrorContains(t, err, "only to daemon extensions")
}
