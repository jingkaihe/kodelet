package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/chat"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/jingkaihe/kodelet/pkg/webplugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func installSDKCompanion(t *testing.T, f *daemonRunFixture) {
	t.Helper()
	dir := filepath.Join(f.root, ".kodelet", "plugins", "test@sdk", "extensions", "echo")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	const executable = "kodelet-extension-echo"
	if f.sdk == "go" {
		buildGoSDKSource(f.ctx, t, dir, executable, workspaceRPCGoFixture)
		return
	}
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	dist, err := filepath.Abs("../../sdk/typescript/dist/index.js")
	require.NoError(t, err)
	script := filepath.Join(dir, "echo.mjs")
	source := fmt.Sprintf(workspaceRPCTypeScriptFixture, "file://"+dist)
	require.NoError(t, os.WriteFile(script, []byte(source), 0o600))
	launcher := fmt.Sprintf("#!/bin/sh\nexec %q %q\n", node, script)
	require.NoError(t, os.WriteFile(filepath.Join(dir, executable), []byte(launcher), 0o700))
}

func testDaemonWorkspaceRPC(t *testing.T, f *daemonRunFixture, conversationID string) {
	const extensionID = "test@sdk/echo"
	installSDKCompanion(t, f)

	// Probe actual agent discovery: a missing or failed extension must not pass the no-tools check.
	inventory, err := f.client.ToolInventory(f.ctx, chat.WorkspaceTarget{ConversationID: conversationID})
	require.NoError(t, err)
	require.Len(t, inventory.Plugins, 1)
	require.Len(t, inventory.Plugins[0].Extensions, 1)
	ext := inventory.Plugins[0].Extensions[0]
	require.Equal(t, extensionID, ext.ID)
	require.Equal(t, protocol.InventoryScopeGlobal, ext.Scope)
	require.Equal(t, protocol.InventoryStatusReady, ext.Status)
	assert.Empty(t, ext.Tools)

	upload := webplugins.InstallRequest{
		Manifest: webplugins.Manifest{
			Name: "sdk", APIVersion: 1,
			RunnerRPC: &webplugins.RunnerRPC{Extension: extensionID, Version: 2, Methods: []string{"workspace.echo"}},
		},
		Bundle: []byte("export default function () {}"),
	}
	upload.Approve()
	installed, err := f.client.InstallWebPlugin(f.ctx, upload)
	require.NoError(t, err)
	endpoint := f.serverURL + "/api/web-plugins/sdk/" + installed.Digest + "/runner-rpc"
	token := os.Getenv("KODELET_AUTH_TOKEN")
	runners, _, err := fetchRunners(f.ctx, f.serverURL, token)
	require.NoError(t, err)
	require.Len(t, runners, 1)
	require.Equal(t, f.runnerID, runners[0].ID)
	require.True(t, runners[0].WorkspaceRPC)

	for _, kind := range []string{"saved", "draft"} {
		t.Run(kind, func(t *testing.T) {
			target := map[string]any{"kind": kind, "runnerId": f.runnerID, "generation": runners[0].Generation}
			marker := "runner-file-evidence"
			wantContext := map[string]any{
				"cwd": f.workspace, "runnerId": f.runnerID, "plugin": "sdk", "userId": "token",
				"roles": []any{"user", "terminal", "runner-admin", "admin"},
			}
			if kind == "saved" {
				target["conversationId"] = conversationID
				wantContext["conversationId"] = conversationID
			} else {
				draft := filepath.Join(f.root, "draft-workspace")
				marker = "draft-file-evidence"
				require.NoError(t, os.Mkdir(draft, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(draft, "marker.txt"), []byte(marker), 0o600))
				target["draftId"], target["cwd"] = "sdk-draft", draft
				wantContext["cwd"] = draft
			}
			data, err := json.Marshal(map[string]any{"target": target, "method": "workspace.echo", "input": f.sdk})
			require.NoError(t, err)
			req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, endpoint, bytes.NewReader(data))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer res.Body.Close()
			var reply map[string]any
			require.NoError(t, json.NewDecoder(res.Body).Decode(&reply))
			require.Equal(t, http.StatusOK, res.StatusCode, "RPC failure: %v", reply["code"])
			assert.Equal(t, map[string]any{"result": map[string]any{
				"echo": f.sdk, "marker": marker, "context": wantContext,
			}}, reply)
		})
	}
}

const workspaceRPCGoFixture = `package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
)

func main() {
	ext := extension.New(extension.Metadata{})
	extension.RegisterRPC(ext, extension.RPC[string, map[string]any]{
		Name: "workspace.echo", Version: 2,
		Execute: func(_ context.Context, input string, rc *extension.RPCContext) (map[string]any, error) {
			data, err := os.ReadFile(filepath.Join(rc.CWD, "marker.txt"))
			return map[string]any{"echo": input, "marker": string(data), "context": rc}, err
		},
	})
	ext.Main()
}
`

const workspaceRPCTypeScriptFixture = `import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { defineExtension, runExtension, z } from %q;

await runExtension(defineExtension(ext => {
  ext.registerRPC({
    name: "workspace.echo", version: 2,
    inputSchema: z.string(),
    outputSchema: z.object({ echo: z.string(), marker: z.string(), context: z.unknown() }),
    async execute(echo, { signal, config, ...context }) {
      const marker = await readFile(join(context.cwd, "marker.txt"), { encoding: "utf8", signal });
      return { echo, marker, context };
    },
  });
}));
`
