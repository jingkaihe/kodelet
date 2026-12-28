package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jingkaihe/kodelet/sdk/go/extension"
	"github.com/pkg/errors"
)

const (
	schedulerRetry    = time.Minute
	schedulerShutdown = 5 * time.Second
)

// configureHost declares where the extension runs, and starts the scheduler
// once it really runs in the Kodelet server. A runner starts the extension only
// briefly, to learn that it belongs elsewhere.
func configureHost(ext *extension.Extension, autoApprove bool, startScheduler func()) {
	ext.OnInitialize(func(_ context.Context, params extension.InitializeParams) error {
		host, err := configuredHost(params.Extension.Config)
		if err != nil {
			return err
		}
		if host == extension.HostDaemon && !autoApprove {
			return errors.New("auto_approve: false needs host: runner, because daemon extensions cannot ask the user")
		}
		ext.SetMetadata(extension.Metadata{Name: "schedule", Version: version, Host: host})
		if host == extension.HostDaemon && params.Extension.Host == extension.HostDaemon {
			startScheduler()
		}
		return nil
	})
}

func configuredHost(config map[string]any) (extension.Host, error) {
	raw, ok := config["host"]
	if !ok || raw == nil {
		return extension.HostRunner, nil
	}
	switch host, _ := raw.(string); extension.Host(host) {
	case extension.HostDaemon, extension.HostRunner:
		return extension.Host(host), nil
	}
	return "", errors.New("schedule config.host must be daemon or runner")
}

// hostedScheduler runs the schedule daemon inside the extension.
type hostedScheduler struct {
	settings func() (daemonSettings, error)
	run      func(ctx context.Context, settings daemonSettings, logger *slog.Logger) error
	retry    time.Duration
	cancel   context.CancelFunc
	done     chan struct{}
}

// start keeps the scheduler running until stop. While a separately installed
// schedule daemon holds the database lock, it only waits to take over, so a
// schedule never runs twice.
func (h *hostedScheduler) start(ctx context.Context) {
	ctx, h.cancel = context.WithCancel(ctx)
	h.done = make(chan struct{})
	go func() {
		defer close(h.done)
		reported := ""
		for {
			settings, err := h.settings()
			if err == nil {
				err = h.run(ctx, settings, slog.Default())
			}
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
			case <-time.After(h.retry):
			}
		}
	}()
}

// stop lets the scheduler detach from its runs, which continue on the server.
func (h *hostedScheduler) stop() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(schedulerShutdown):
	}
}
