package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/jingkaihe/kodelet/sdk/go/extension/extensiontest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMemoryChoosesItsHost(t *testing.T) {
	profile := map[string]any{"provider": "openai", "model": "small"}
	for _, test := range []struct {
		name   string
		config map[string]any
		want   extension.Host
		err    string
	}{
		{name: "default", want: extension.HostDaemon},
		{name: "runner", config: map[string]any{"host": "runner"}, want: extension.HostRunner},
		{name: "recall", config: map[string]any{"recall": true}, want: extension.HostDaemon},
		{name: "recall profile", config: map[string]any{"recall": true, "profile": profile}, want: extension.HostRunner},
		{name: "recall profile in the daemon", config: map[string]any{"host": "daemon", "recall": true, "profile": profile}, err: "needs memory config.host: runner"},
		{name: "invalid", config: map[string]any{"host": 1}, err: "must be daemon or runner"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, initialized, err := newHarness(t, &fakeQuerier{}, noRecall, test.config)
			if test.err != "" {
				require.ErrorContains(t, err, test.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, initialized.Host)
		})
	}
}

func TestMemoryAsksTheDaemonDirectly(t *testing.T) {
	elsewhere := &fakeQuerier{respond: func(int, string) (agent.ConversationQueryResult, error) {
		t.Error("the daemon must not start kodelet acp to query itself")
		return agent.ConversationQueryResult{}, nil
	}}
	var asked []map[string]any
	h := extensiontest.New(newExtension(elsewhere, noRecall), &extensiontest.Options{
		Host: func(_ context.Context, call extensiontest.HostCall) (any, error) {
			assert.Equal(t, "kodelet.conversations.query", call.Method)
			var params map[string]any
			require.NoError(t, call.DecodeParams(&params))
			asked = append(asked, params)
			if len(asked) == 2 {
				return nil, &extension.RPCError{Code: -32602, Message: "no such column: nope"}
			}
			return json.RawMessage(`{"columns":["n"],"rows":[[7]],"truncated":false,"truncatedCells":0,"indexPending":0,"elapsedMs":1}`), nil
		},
	})
	defer h.Close()
	params := extensiontest.DefaultInitializeParams()
	params.Extension.Host = extension.HostDaemon
	params.Capabilities = map[string]any{"tools": true, "conversations": map[string]any{"query": true}}
	_, err := h.Initialize(t.Context(), &params)
	require.NoError(t, err)

	result := run(t, h, queryToolName, map[string]any{"sql": "SELECT count(*) AS n FROM conversations", "max_rows": 5})
	require.Empty(t, result.Error)
	assert.Contains(t, result.Content, "7")
	assert.Equal(t, "SELECT count(*) AS n FROM conversations", asked[0]["sql"])
	assert.EqualValues(t, 5, asked[0]["maxRows"])
	assert.Contains(t, run(t, h, queryToolName, map[string]any{"sql": "SELECT nope"}).Error, "no such column: nope")
}
