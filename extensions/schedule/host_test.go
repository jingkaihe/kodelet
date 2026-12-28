package main

import (
	"context"
	"errors"
	"log/slog"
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
	lock, err := acquireDaemonLock(path)
	require.NoError(t, err)
	var attempts, running atomic.Int32
	scheduler := &hostedScheduler{
		retry:    10 * time.Millisecond,
		settings: func() (daemonSettings, error) { return daemonSettings{DBPath: path}, nil },
		run: func(ctx context.Context, settings daemonSettings, _ *slog.Logger) error {
			attempts.Add(1)
			own, err := acquireDaemonLock(settings.DBPath)
			if err != nil {
				return err
			}
			defer own.Close()
			running.Add(1)
			<-ctx.Done()
			running.Add(-1)
			return ctx.Err()
		},
	}
	scheduler.start(t.Context())
	require.Eventually(t, func() bool { return attempts.Load() > 2 }, time.Second, time.Millisecond)
	assert.Zero(t, running.Load(), "an installed schedule daemon keeps the schedules")
	require.NoError(t, lock.Close())
	require.Eventually(t, func() bool { return running.Load() == 1 }, time.Second, time.Millisecond)
	scheduler.stop()
	assert.Zero(t, running.Load(), "stopping waits for the scheduler")
	(&hostedScheduler{}).stop()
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

func TestHostedSchedulerReportsSettingsErrors(t *testing.T) {
	var asked atomic.Int32
	scheduler := &hostedScheduler{retry: time.Millisecond, settings: func() (daemonSettings, error) {
		asked.Add(1)
		return daemonSettings{}, errors.New("invalid poll_interval")
	}}
	scheduler.start(t.Context())
	require.Eventually(t, func() bool { return asked.Load() > 1 }, time.Second, time.Millisecond)
	scheduler.stop()
}
