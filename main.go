// Command action-runner-scaler starts one ephemeral GitHub Actions runner per waiting job.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
)

// version is set at build time with -ldflags -X main.version=<version>.
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	deps := cli.DefaultDependencies()
	deps.Version = version
	deps.Stdout = os.Stdout
	code := cli.Main(ctx, os.Args[1:], deps, os.Stderr)
	stop()
	os.Exit(code)
}
