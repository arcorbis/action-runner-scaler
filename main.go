// Command action-runner-scaler starts one ephemeral GitHub Actions runner per waiting job.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/arcorbis/action-runner-scaler/internal/command"
)

// version is set at build time with -ldflags -X main.version=<version>.
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	deps := command.DefaultDependencies()
	deps.Version = version
	deps.Stdout = os.Stdout
	if err := command.Run(ctx, os.Args[1:], deps, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "action-runner-scaler:", err)
		stop()
		os.Exit(1)
	}
}
