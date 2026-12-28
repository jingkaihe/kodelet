package controlplane

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDaemonExtensionHelper is a daemon extension with one tool, which counts
// saved events and reports which conversation and runner asked.
func TestDaemonExtensionHelper(_ *testing.T) {
	if os.Getenv("KODELET_TEST_DAEMON_HELPER") != "1" {
		return
	}
	reader, pending := bufio.NewReader(os.Stdin), json.RawMessage(nil)
	var caller extensions.ExtensionCallContext
	send := func(message map[string]any) {
		message["jsonrpc"] = "2.0"
		data, _ := json.Marshal(message)
		fmt.Printf("Content-Length: %d\r\n\r\n%s", len(data), data)
	}
	for {
		request, err := readNativeReleaseMessage(reader)
		if err != nil {
			os.Exit(0)
		}
		switch request.Method {
		case "extension.initialize":
			send(map[string]any{"id": request.ID, "result": extensions.InitializeResult{
				Name: "helper", Version: "1.2.3", Host: extensions.HostDaemon,
				Tools: []extensions.ToolRegistration{{Name: "count_events", Description: "Count events.", InputSchema: map[string]any{"type": "object"}}},
			}})
		case "extension.tool.execute":
			var params struct {
				Context extensions.ExtensionCallContext `json:"context"`
			}
			_ = json.Unmarshal(request.Params, &params)
			pending, caller = request.ID, params.Context
			send(map[string]any{"id": 1, "method": extensions.ConversationQueryMethod, "parentId": request.ID, "params": map[string]any{
				"sql": "SELECT count(*) FROM events WHERE conversation_id = 'earlier'",
			}})
		case "":
			send(map[string]any{"id": pending, "result": map[string]any{
				"content":           "counted",
				"structuredContent": map[string]any{"answer": request.Result, "conversation": caller.ConversationID, "runner": caller.RunnerID},
			}})
		}
	}
}

func TestDaemonExtensionServesScripts(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	installed := extensions.DefaultConfig()
	installed.DiscoverPath, installed.GlobalDir = false, t.TempDir()
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(installed.GlobalDir, "kodelet-extension-helper")
	require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, "#!/bin/sh\nKODELET_TEST_DAEMON_HELPER=1 exec %q -test.run '^TestDaemonExtensionHelper$'\n", executable), 0o700))
	f := newAgentFixture(t, map[string]any{"code_mode": "only"}, func(config *ServerConfig) {
		config.Extensions = func() (extensions.Config, error) { return installed, nil }
	})
	require.Eventually(t, func() bool { return len(f.server.daemonExtensions.Tools()) == 1 }, 5*time.Second, 10*time.Millisecond)
	f.run(chat.ChatRequest{ConversationID: "earlier"})

	script, err := json.Marshal(map[string]string{"code": `
		const [shell, counted] = await Promise.all([
			tools.bash({description: "say", command: "echo from the runner", timeout: 10}),
			tools.count_events({}),
		]);
		return {shell: shell.text.trim(), events: counted.data.answer.rows[0][0], conversation: counted.data.conversation, runner: counted.data.runner};
	`})
	require.NoError(t, err)
	answers := f.run(chat.ChatRequest{ConversationID: "later"}, calls("code_execute", string(script)))
	runnerID := f.server.EmbeddedRunnerStatus().RunnerID
	assert.Regexp(t, `"events":[1-9]`, answers[0], "the daemon indexes earlier conversations before it answers")
	assert.Contains(t, answers[0], `"shell":"from the runner"`)
	assert.Contains(t, answers[0], `"conversation":"later","runner":"`+runnerID+`"`)

	inventory, err := f.client.ToolInventory(t.Context(), chat.WorkspaceTarget{RunnerID: runnerID})
	require.NoError(t, err)
	require.Len(t, inventory.Extensions, 1)
	assert.Equal(t, protocol.InventoryScopeDaemon, inventory.Extensions[0].Scope)
	assert.Equal(t, protocol.InventoryStatusReady, inventory.Extensions[0].Status)
	assert.Equal(t, "count_events", inventory.Extensions[0].Tools[0].Name)
}
