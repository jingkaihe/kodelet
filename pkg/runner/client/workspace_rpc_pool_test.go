package client

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/jingkaihe/kodelet/pkg/pluginrpc"
	"github.com/jingkaihe/kodelet/pkg/runner/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *runnerRPCFixture) async(ctx context.Context, t *testing.T, action string) <-chan protocol.WorkspaceExtensionCallResult {
	t.Helper()
	params := f.params
	params.Input = mustJSON(t, map[string]string{"action": action})
	raw := mustJSON(t, params)
	done := make(chan protocol.WorkspaceExtensionCallResult, 1)
	go func() {
		done <- f.service.workspaceExtensionCall(ctx, raw)
	}()
	return done
}

func (f *runnerRPCFixture) waitMarker(t *testing.T, marker string) {
	t.Helper()
	require.True(t, osutil.WaitForFiles(5*time.Second, 5*time.Millisecond, filepath.Join(f.params.CWD, marker)), marker)
}

func (f *runnerRPCFixture) users() int {
	pool := f.service.workspaceRPC
	pool.mu.Lock()
	defer pool.mu.Unlock()
	for key, slot := range pool.entries {
		if key.conversation == f.params.ConversationID {
			return slot.users
		}
	}
	return 0
}

func TestWorkspaceRPCRechecksQueuedDirectory(t *testing.T) {
	for _, mode := range []string{"removed", "redirected"} {
		t.Run(mode, func(t *testing.T) {
			f := newRunnerRPCFixture(t, false)
			owner := f.async(t.Context(), t, "hold")
			f.waitMarker(t, "holding")
			cwd := f.params.CWD
			f.params.CWD = filepath.Join(t.TempDir(), "alias")
			require.NoError(t, os.Symlink(cwd, f.params.CWD))
			waiter := f.async(t.Context(), t, "list")
			require.Eventually(t, func() bool { return f.users() == 2 }, time.Second, time.Millisecond)

			require.NoError(t, os.Remove(f.params.CWD))
			if mode == "redirected" {
				require.NoError(t, os.Symlink(t.TempDir(), f.params.CWD))
			}
			require.NoError(t, os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600))
			unpackRunnerRPC(t, awaitRunner(t, owner))
			reply := awaitRunner(t, waiter)
			assert.Equal(t, "stale_target", reply.Error)
			assert.Empty(t, reply.Result)
		})
	}
}

func TestWorkspaceRPCSerializesAndRechecksAfterWaiting(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	owner := f.async(t.Context(), t, "hold")
	f.waitMarker(t, "holding")

	// An unrelated target starts while the original is blocked.
	other := f.params
	other.ConversationID = "c2"
	second := unpackRunnerRPC(t, f.call(t, other))
	assert.Equal(t, 1, second.Count)
	short, stop := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer stop()
	assert.Equal(t, "timeout", awaitRunner(t, f.async(short, t, "never")).Error)
	assert.Equal(t, 1, f.users())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiter := f.async(ctx, t, "never")
	var queued []<-chan protocol.WorkspaceExtensionCallResult
	for range workspaceRPCQueue - 1 {
		queued = append(queued, f.async(t.Context(), t, "never"))
	}
	require.Eventually(t, func() bool { return f.users() == 1+workspaceRPCQueue }, time.Second, time.Millisecond)
	assert.Equal(t, "busy", f.call(t, f.params).Error)
	cancel()
	assert.Equal(t, "cancelled", awaitRunner(t, waiter).Error)
	assert.Equal(t, workspaceRPCQueue, f.users(), "cancelled waiter leaves the queue immediately")
	require.NoError(t, os.WriteFile(f.configPath, []byte("extensions:\n  enabled: false\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(f.params.CWD, "release"), nil, 0o600))
	first := unpackRunnerRPC(t, awaitRunner(t, owner))
	assert.NotEqual(t, first.PID, second.PID)
	for _, done := range queued {
		assert.Equal(t, "forbidden", awaitRunner(t, done).Error)
	}
	assert.Zero(t, f.users())
}

func TestWorkspaceRPCWorkersOverlapAndReuseProcesses(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	held := f.async(t.Context(), t, "hold")
	f.waitMarker(t, "holding")
	other := f.params
	other.Worker = 1
	second := unpackRunnerRPC(t, f.call(t, other))
	assert.Equal(t, 1, second.Count)
	assert.Equal(t, second.PID, unpackRunnerRPC(t, f.call(t, other)).PID)
	require.NoError(t, os.WriteFile(filepath.Join(f.params.CWD, "release"), nil, 0o600))
	first := unpackRunnerRPC(t, awaitRunner(t, held))
	assert.NotEqual(t, first.PID, second.PID)
	assert.Equal(t, first.Context, second.Context)
	assert.Equal(t, first.PID, unpackRunnerRPC(t, f.call(t, f.params)).PID)
	for _, worker := range []int{-1, pluginrpc.RunnerConcurrency} {
		other.Worker = worker
		assert.Equal(t, "invalid_input", f.call(t, other).Error)
	}
}

func TestWorkspaceRPCSharesConcurrentStartup(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	results := make([]<-chan protocol.WorkspaceExtensionCallResult, workspaceRPCQueue+1)
	for i := range results {
		results[i] = f.async(t.Context(), t, "list")
	}
	pids := map[int]bool{}
	counts := map[int]bool{}
	for _, result := range results {
		reply := unpackRunnerRPC(t, awaitRunner(t, result))
		pids[reply.PID] = true
		counts[reply.Count] = true
	}
	assert.Len(t, pids, 1)
	assert.Len(t, counts, len(results))
}

func TestWorkspaceRPCCancelDisconnectAndShutdown(t *testing.T) {
	for _, mode := range []string{"cancel", "disconnect", "shutdown", "refresh", "reregister"} {
		t.Run(mode, func(t *testing.T) {
			f := newRunnerRPCFixture(t, false)
			unpackRunnerRPC(t, f.call(t, f.params))
			host := f.onlyHost(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := f.async(ctx, t, "cancel")
			f.waitMarker(t, "waiting")
			switch mode {
			case "cancel":
				cancel()
			case "disconnect":
				require.NoError(t, f.service.AbortActiveRun(t.Context()))
			case "shutdown":
				require.NoError(t, f.service.Close())
			case "reregister":
				require.NoError(t, f.service.SetRegistration(protocol.RegisterResult{RunnerID: "runner-1", Generation: 2}))
			case "refresh":
				require.NoError(t, os.WriteFile(f.configPath, []byte("extensions:\n  enabled: false\n"), 0o600))
				f.service.refreshWorkspaceRPC()
			}
			reply := awaitRunner(t, result)
			assert.Equal(t, "cancelled", reply.Error)
			assert.Empty(t, reply.Result, "never return the late reply")
			assert.False(t, host.Alive())
			marker, err := os.ReadFile(filepath.Join(f.params.CWD, "cancelled"))
			require.NoError(t, err)
			assert.JSONEq(t, `{"id":3}`, string(marker))
		})
	}
}

func TestWorkspaceRPCIdleAndCapacityEviction(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	pool := f.service.workspaceRPC
	unpackRunnerRPC(t, f.call(t, f.params))
	idle := f.onlyHost(t)
	for i := range workspaceRPCProcesses {
		slot, code := pool.reserve(workspaceRPCKey{draft: fmt.Sprint(i)})
		require.Empty(t, code)
		t.Cleanup(func() { pool.release(slot) })
	}
	assert.False(t, idle.Alive(), "oldest idle process was evicted to admit the last slot")
	assert.Equal(t, "busy", f.call(t, f.params).Error)
	assert.Len(t, pool.entries, workspaceRPCProcesses)
}

func TestWorkspaceRPCIdleExpiryAndCrash(t *testing.T) {
	f := newRunnerRPCFixture(t, false)
	pool := f.service.workspaceRPC
	pool.idle = 100 * time.Millisecond
	unpackRunnerRPC(t, f.call(t, f.params))
	idle := f.onlyHost(t)
	require.Eventually(t, func() bool { return !idle.Alive() }, 3*time.Second, 5*time.Millisecond)
	p := f.params
	p.Input = json.RawMessage(`{"action":"crash"}`)
	failure := f.call(t, p)
	assert.Equal(t, "failed", failure.Error)
	assert.Empty(t, failure.Result)
	f.waitMarker(t, "crashed")
	pool.mu.Lock()
	assert.Empty(t, pool.entries, "a failed call cannot leave a reusable host")
	pool.mu.Unlock()
	success := unpackRunnerRPC(t, f.call(t, f.params))
	assert.Equal(t, 1, success.Count)
}
