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
		setting     any
		runningIn   extension.Host
		needsAsking bool
		want        extension.Host
		starts      bool
		err         string
	}{
		{name: "runner by default", want: extension.HostRunner},
		{name: "runner by default in the daemon", runningIn: extension.HostDaemon, want: extension.HostRunner},
		{name: "daemon", setting: "daemon", runningIn: extension.HostDaemon, want: extension.HostDaemon, starts: true},
		{name: "daemon, seen by a runner", setting: "daemon", want: extension.HostDaemon},
		{name: "approval", setting: "daemon", runningIn: extension.HostDaemon, needsAsking: true, err: "auto_approve"},
		{name: "invalid", setting: "cloud", err: "must be daemon or runner"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ext := extension.New(extension.Metadata{Name: "schedule"})
			started := false
			configureHost(ext, !test.needsAsking, func() { started = true })
			host := extensiontest.New(ext, nil)
			defer host.Close()
			params := extensiontest.DefaultInitializeParams()
			params.Extension.Host = test.runningIn
			params.Extension.Config = map[string]any{"host": test.setting}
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
