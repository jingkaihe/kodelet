package tools

import "context"

type clockWakeKey struct{}

// ContextWithClockWake installs a one-shot signal for clock_sleep, including
// children of code_execute. It does not cancel any tool or carry user content.
func ContextWithClockWake(ctx context.Context, wake <-chan struct{}) context.Context {
	return context.WithValue(ctx, clockWakeKey{}, wake)
}

// ClockWakeFromContext returns nil when the operation does not support steering.
func ClockWakeFromContext(ctx context.Context) <-chan struct{} {
	wake, _ := ctx.Value(clockWakeKey{}).(<-chan struct{})
	return wake
}
