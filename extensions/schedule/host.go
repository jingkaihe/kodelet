package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/pkg/errors"
)

// schedulerRetry is short, because a reload starts a new copy before the old
// one lets go of the schedules.
const schedulerRetry = 5 * time.Second

// configureHost declares where the extension runs: in the Kodelet server, unless
// the settings need what only a runner offers. It starts the scheduler once it
// really runs in the server, because a runner starts the extension only briefly,
// to learn that it belongs elsewhere.
func configureHost(ext *extension.Extension, autoApprove bool, startScheduler func()) {
	ext.OnInitialize(func(_ context.Context, params extension.InitializeParams) error {
		fallback := extension.HostDaemon
		profiles, _ := parseProfiles(params.Extension.Config) // configureExtension reports errors.
		if !autoApprove || len(profiles.defined()) > 0 {
			fallback = extension.HostRunner // Daemon extensions cannot ask the user or register profiles.
		}
		host, err := extension.ConfiguredHost(params.Extension.Config, fallback)
		if err != nil {
			return err
		}
		ext.SetMetadata(extension.Metadata{Host: host})
		if host == extension.HostDaemon && !autoApprove {
			return errors.New("auto_approve: false needs host: runner")
		}
		if host == extension.HostDaemon && params.Extension.Host == extension.HostDaemon {
			startScheduler()
		}
		return nil
	})
}

// hostScheduler keeps the scheduler running until ctx ends. While a separately
// installed schedule daemon holds the database lock, it only waits to take over,
// so a schedule never runs twice.
func hostScheduler(ctx context.Context, retry time.Duration, run func(context.Context) error) {
	reported := ""
	for {
		err := run(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && err.Error() != reported {
			reported = err.Error()
			slog.Warn("the scheduler is not running here yet; trying again", "error", reported)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}
