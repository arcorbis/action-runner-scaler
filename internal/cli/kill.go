package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

func killAll(ctx context.Context, args []string, deps Dependencies, stderr io.Writer) error {
	flags := flag.NewFlagSet("kill-all", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "path of the JSON configuration file")
	force := flags.Bool("force", false, "confirm termination of this host's runners and their jobs")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" {
		return errors.New("usage: kill-all --config <path> --force")
	}
	if !*force {
		return errors.New("kill-all requires --force because it interrupts runner jobs")
	}

	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	// Include leftover Linux runners whose class was removed from the current configuration.
	for _, class := range runner.Classes() {
		cfg.Classes[class.Name] = 1
	}
	backends, err := newBackends(cfg, deps, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		return fmt.Errorf("prepare runner cleanup: %w", err)
	}

	removed := 0
	var failures []error
	for _, backend := range backends {
		class := backend.class.Name
		names, err := backend.runtime.List(ctx, class)
		if err != nil {
			failures = append(failures, fmt.Errorf("list %s runners", class))
			continue
		}
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return errors.Join(append(failures, err)...)
			}
			if name == backend.image || !runner.IsName(cfg.Host, class, name) {
				continue
			}
			if err := backend.runtime.Stop(ctx, name); err != nil {
				failures = append(failures, fmt.Errorf("stop %s runner %s", class, runner.ID(name)))
				continue
			}
			removed++
		}
	}
	_, err = fmt.Fprintf(deps.Stdout, "Stopped %d runners\n", removed)
	return errors.Join(append(failures, err)...)
}
