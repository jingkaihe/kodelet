package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/pkg/errors"
)

const schedulerRetry = time.Minute

// configureHost declares where the extension runs, and starts the scheduler
// once it really runs in the Kodelet server. A runner starts the extension only
// briefly, to learn that it belongs elsewhere.
func configureHost(ext *extension.Extension, autoApprove bool, startScheduler func()) {
	ext.OnInitialize(func(_ context.Context, params extension.InitializeParams) error {
		host, err := extension.ConfiguredHost(params.Extension.Config, extension.HostRunner)
		if err != nil {
			return err
		}
		ext.SetMetadata(extension.Metadata{Host: host})
		if host == extension.HostDaemon && !autoApprove {
			return errors.New("auto_approve: false needs host: runner, because daemon extensions cannot ask the user")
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
			slog.Warn("the scheduler is not running here; trying again every minute", "error", reported)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}
