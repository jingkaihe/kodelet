// kodelet-extension-memory lets agents recall past work by searching and
// querying the event log of saved Kodelet conversations.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/pkg/errors"

	"github.com/jingkaihe/kodelet/sdk/go/agent"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("kodelet-extension-memory", version)
		return
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	// Conversation queries start a short-lived kodelet acp process per call,
	// inheriting the runner's daemon configuration.
	client := agent.NewClient(agent.ClientOptions{})
	defer client.Close()
	ext := newExtension(client, recallWithAgent)
	if err := ext.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("memory extension failed", "error", err)
		os.Exit(1)
	}
}
