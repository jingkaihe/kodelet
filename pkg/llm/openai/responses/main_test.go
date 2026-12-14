package responses

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jingkaihe/kodelet/pkg/llm/internal/llmtest"
)

func TestMain(m *testing.M) {
	// Retry backoff is covered by its own tests; other tests retry immediately.
	responsesRetrySleepFunc = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	os.Exit(llmtest.Run(m))
}
