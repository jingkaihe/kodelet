package main

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/jingkaihe/kodelet/sdk/go/extension/extensiontest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtensionDeclaresItsHost(t *testing.T) {
	for _, test := range []struct {
		name        string
		config      map[string]any
		runningIn   extension.Host
		needsAsking bool
		want        extension.Host
		starts      bool
		err         string
	}{
		{name: "daemon by default", runningIn: extension.HostDaemon, want: extension.HostDaemon, starts: true},
		{name: "daemon, seen by a runner", want: extension.HostDaemon},
		{name: "runner", config: map[string]any{"host": "runner"}, runningIn: extension.HostDaemon, want: extension.HostRunner},
		{name: "approval", runningIn: extension.HostDaemon, needsAsking: true, want: extension.HostRunner},
		{name: "approval in the daemon", config: map[string]any{"host": "daemon"}, needsAsking: true, err: "auto_approve"},
		{name: "existing profiles", config: map[string]any{"profiles": map[string]any{"work": "For work."}}, want: extension.HostDaemon},
		{
			name:   "defined profiles",
			config: map[string]any{"profiles": map[string]any{"cheap": map[string]any{"description": "Cheap.", "provider": "openai", "model": "small"}}},
			want:   extension.HostRunner,
		},
		{name: "invalid", config: map[string]any{"host": "cloud"}, err: "must be daemon or runner"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ext := extension.New(extension.Metadata{Name: "schedule"})
			started := false
			configureHost(ext, !test.needsAsking, func() { started = true })
			host := extensiontest.New(ext, nil)
			defer host.Close()
			params := extensiontest.DefaultInitializeParams()
			params.Extension.Host = test.runningIn
			params.Extension.Config = test.config
			result, err := host.Initialize(t.Context(), &params)
			if test.err != "" {
				require.ErrorContains(t, err, test.err)
				assert.False(t, started)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, result.Host)
			assert.Equal(t, test.starts, started, "only the copy in the daemon may schedule")
		})
	}
}

func TestServerLeavesOutDefinedProfiles(t *testing.T) {
	ext := extension.New(extension.Metadata{Name: "schedule"})
	configureExtension(ext, &storeOpener{}, time.Now, true)
	host := extensiontest.New(ext, nil)
	defer host.Close()
	params := extensiontest.DefaultInitializeParams()
	params.Extension.Host = extension.HostDaemon
	params.Extension.Config = map[string]any{
		"host":     "daemon",
		"profiles": map[string]any{"cheap": map[string]any{"description": "Cheap.", "provider": "openai", "model": "small"}},
	}
	params.Capabilities["profiles"] = map[string]any{"remote": true}
	result, err := host.Initialize(t.Context(), &params)
	require.NoError(t, err)
	assert.Empty(t, result.Profiles, "the server refuses an extension that registers one")
	assert.NotEmpty(t, result.Tools)
}

func TestHostedSchedulerWaitsForTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schedule.db")
	installed, err := acquireDaemonLock(path)
	require.NoError(t, err)
	var attempts atomic.Int32
	running, stopped := make(chan struct{}), make(chan struct{})
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		defer close(stopped)
		hostScheduler(ctx, 10*time.Millisecond, func(ctx context.Context) error {
			attempts.Add(1)
			lock, err := acquireDaemonLock(path)
			if err != nil {
				return err
			}
			defer lock.Close()
			close(running)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	require.Eventually(t, func() bool { return attempts.Load() > 2 }, time.Second, time.Millisecond)
	select {
	case <-running:
		t.Fatal("an installed schedule daemon keeps the schedules")
	default:
	}
	require.NoError(t, installed.Close())
	<-running
	stop()
	<-stopped
}

func TestDaemonSettingsHaveDefaultsWithoutFlags(t *testing.T) {
	t.Setenv("KODELET_BASE_PATH", t.TempDir())
	settings, err := extensionSettingsFrom(newCLI().v)
	require.NoError(t, err)
	daemon, err := settings.Daemon()
	require.NoError(t, err)
	assert.Equal(t, defaultDaemonConfig(), daemon.Config)
	assert.Equal(t, "kodelet", daemon.Kodelet)
}
