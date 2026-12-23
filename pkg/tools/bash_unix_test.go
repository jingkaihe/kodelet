//go:build unix

package tools

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Background processes inherit the command's output. Holding it open must not
// delay a timeout or cancellation, whether or not the shell is still running.
func TestBashTool_Execute_EndsWhileOutputIsHeldOpen(t *testing.T) {
	t.Parallel()
	const holder = "sleep 60 & echo PID:$!"
	for _, test := range []struct {
		name, command string
		detached      bool // Left the process group, so the group kill cannot reach it.
	}{
		{name: "shell running, child in group", command: holder + "; sleep 60"},
		{name: "shell running, detached child", command: "set -m; " + holder + "; sleep 60", detached: true},
		{name: "shell exited, child in group", command: holder},
		{name: "shell exited, detached child", command: "set -m; " + holder, detached: true},
		{name: "shell failed, child in group", command: holder + "; exit 3"},
		{name: "shell closed its own output", command: "echo PID:$$; exec >/dev/null 2>&1; sleep 60"},
		{name: "detached child keeps writing", command: "set -m; while :; do echo noise; sleep 0.01; done & echo PID:$!"},
	} {
		for _, stop := range []string{"timeout", "cancel"} {
			t.Run(test.name+"/"+stop, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				input := BashInput{Description: "Hold output open", Command: test.command, Timeout: 1}
				if stop == "cancel" {
					input.Timeout = 60
					time.AfterFunc(time.Second, cancel)
				}
				params, err := json.Marshal(input)
				require.NoError(t, err)

				start := time.Now()
				result := NewBashTool(false).Execute(ctx, NewBasicState(t.Context()), string(params))
				elapsed := time.Since(start)

				_, after, found := strings.Cut(result.GetResult(), "PID:")
				require.True(t, found, "output before the end is kept: %q", result.GetResult())
				pid, err := strconv.Atoi(strings.Fields(after)[0])
				require.NoError(t, err)
				t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

				// The limit, the graceful kill, and draining, with room for a busy machine.
				assert.Less(t, elapsed, 20*time.Second)
				assert.True(t, result.IsError())
				if stop == "timeout" {
					assert.Equal(t, "Command timed out after 1 seconds", result.GetError())
				}
				assert.Equal(t, stop == "timeout", result.StructuredData().Data.(map[string]any)["timedOut"])
				if test.detached {
					assert.NoError(t, syscall.Kill(pid, 0), "detached processes are left alone")
					return
				}
				assert.Eventually(t, func() bool {
					return syscall.Kill(pid, 0) != nil
				}, 5*time.Second, 20*time.Millisecond, "process %d outlived the command", pid)
			})
		}
	}
}

func TestBashTool_Execute_WaitsForLateBackgroundOutput(t *testing.T) {
	t.Parallel()
	for name, prefix := range map[string]string{"in group": "", "detached": "set -m; "} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			params, err := json.Marshal(BashInput{
				Description: "Write after the shell exits",
				// Later than the drain limit, which must only apply once stopped.
				Command: prefix + "(sleep 2.5; echo late) & echo early",
				Timeout: 60,
			})
			require.NoError(t, err)
			result := NewBashTool(false).Execute(t.Context(), NewBasicState(t.Context()), string(params))
			require.False(t, result.IsError(), result.GetError())
			assert.Equal(t, "early\nlate\n", result.GetResult())
			assert.Equal(t, 0, result.StructuredData().Data.(map[string]any)["exitCode"])
		})
	}
}
