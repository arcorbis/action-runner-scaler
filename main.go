// Command action-runner-scaler starts one ephemeral GitHub Actions runner per waiting job.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

// version is set at build time with -ldflags -X main.version=<version>.
var version = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == tart.SupervisorCommand {
		resource, err := logging.NewResource(logging.ResourceConfig{Version: version, LookupEnv: os.LookupEnv, PID: os.Getpid()})
		if err != nil {
			os.Exit(1)
		}
		logger := slog.New(logging.NewHandler(os.Stderr, resource, nil))
		os.Exit(tart.Supervise(os.Stdin, os.NewFile(3, "ready"), logger))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	deps := cli.DefaultDependencies()
	deps.Version = version
	deps.Stdout = os.Stdout
	code := cli.Main(ctx, os.Args[1:], deps, os.Stderr)
	stop()
	os.Exit(code)
}
