package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/binaries"
	"github.com/stretchr/testify/require"
)

// installSearchTools puts ripgrep and fd in the developer's home if they are
// missing, although a test has pointed HOME at a temporary directory.
var installSearchTools = sync.OnceFunc(func() {
	defer os.Setenv("HOME", os.Getenv("HOME"))
	os.Setenv("HOME", goSDKBuildHome)
	binaries.EnsureDepsInstalled(context.Background())
})

// shareSearchTools lets a runner with a home of its own start without downloading
// ripgrep and fd, which can take longer than a test waits for it.
func shareSearchTools(t *testing.T, home string) {
	t.Helper()
	installSearchTools()
	bin := filepath.Join(home, ".kodelet", "bin")
	if _, err := os.Lstat(bin); err == nil {
		return
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(bin), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(goSDKBuildHome, ".kodelet", "bin"), bin))
}

// startsRunner reports whether a command can start a runner. Other clients must
// leave their home alone, unless a test already set it up for a local server.
func startsRunner(home string, args []string) bool {
	if args[0] == "serve" || len(args) > 1 && args[0] == "runner" && args[1] == "start" {
		return true
	}
	_, err := os.Stat(filepath.Join(home, ".kodelet", "config.yaml"))
	return err == nil
}
