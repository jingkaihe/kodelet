package files_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/extensions"
)

// Exercise actual installed-package discovery, framed stdio and both schema
// checks. Neither the user's plugins nor the source checkout are the workspace.
func TestInstalledFiles(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("the Files companion requires Python 3")
	}
	home, workspace := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KODELET_BASE_PATH", home)
	const script = "kodelet-extension-files"
	source, err := os.ReadFile(filepath.Join("..", "extensions", "files", script))
	require.NoError(t, err)
	dir := filepath.Join(home, ".kodelet", "plugins", "kodelet@files", "extensions", "files")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, script), source, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("Hello"), 0o600))

	installed, err := extensions.ResolveWorkspaceExtension(
		"kodelet@files/files", workspace, extensions.DefaultConfig(), extensions.DefaultConfig(),
	)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	rpc, err := installed.Start(ctx, extensions.WorkspaceRPCContext{
		RunnerID: "test", UserID: "tester", Roles: []string{"terminal"}, Plugin: "files",
	})
	require.NoError(t, err)
	defer rpc.Close()
	for _, tc := range []struct{ method, input, want string }{
		{"files.list", `{"path":"."}`, `{"entries":[{"name":"a.txt","kind":"file"}]}`},
		{"files.read", `{"path":"a.txt"}`, `{"size":5,"binary":false,"text":"Hello","truncated":false}`},
		{"files.read", `{"path":"missing"}`, `{"error":"missing"}`},
		{"files.search", `{"name":"*.TXT"}`, `{"matches":[{"path":"a.txt"}],"limited":false}`},
	} {
		raw, err := rpc.Call(ctx, tc.method, 1, json.RawMessage(tc.input))
		require.NoError(t, err, "%s %s", tc.method, tc.input)
		require.JSONEq(t, tc.want, string(raw))
	}
	for _, tc := range []struct{ method, input string }{
		{"files.read", `{"path":"../escape"}`},
		{"files.search", `{"name":"*","path":"/"}`},
		{"files.search", `{}`},
	} {
		_, err = rpc.Call(ctx, tc.method, 1, json.RawMessage(tc.input))
		require.ErrorIs(t, err, extensions.RPCInvalidInput, "%s %s", tc.method, tc.input)
	}
}
