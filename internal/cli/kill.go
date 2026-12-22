package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

func killAll(ctx context.Context, command string, args []string, deps Dependencies, stderr io.Writer) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "path of the JSON configuration file")
	force := flags.Bool("force", false, "confirm termination of this host's runners and their jobs")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" {
		return fmt.Errorf("usage: %s --config <path> --force", command)
	}
	if !*force {
		return fmt.Errorf("%s requires --force because it interrupts runner jobs", command)
	}

	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if command == "stop" {
		if err := stopService(ctx, deps); err != nil {
			return fmt.Errorf("stop the scaler service: %w", err)
		}
	}
	// Include leftover Linux runners whose class was removed from the current configuration.
	cfg.Classes = nil
	for _, class := range runner.Classes() {
		cfg.Classes = append(cfg.Classes, class.Name)
	}
	logger := slog.New(slog.DiscardHandler)
	var backends []backend
	if command == "stop" {
		backends, err = stoppedServiceBackends(ctx, cfg, deps, logger)
	} else {
		backends, err = newBackends(cfg, deps, logger, nil)
	}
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

// stoppedServiceBackends can clean a running machine without starting a stopped one.
func stoppedServiceBackends(ctx context.Context, cfg config.Config, deps Dependencies, logger *slog.Logger) ([]backend, error) {
	runtime, err := deps.NewPodman(cfg.Podman.Path, cfg.Podman.Environment, logger, nil)
	if err != nil {
		return nil, err
	}
	if cfg.Podman.Machine != "" {
		state, err := runtime.Output(ctx, "machine", "inspect", "--format", "{{.State}}", cfg.Podman.Machine)
		if err != nil {
			return nil, errors.New("inspect the Podman machine")
		}
		if strings.TrimSpace(state) == "stopped" {
			cfg.Classes = nil
		}
	}
	return backendsWithPodman(cfg, deps, logger, nil, podmanParts{runtime: runtime})
}

func stopService(ctx context.Context, deps Dependencies) error {
	switch deps.GOOS {
	case "darwin":
		uid := deps.Getuid()
		if uid == 0 {
			return errors.New("run stop as the user who owns the launch agent")
		}
		// An agent that launchd does not hold is already stopped.
		wait := launchd.WaitCommand(uid)
		if deps.RunCommand(ctx, wait[0], wait[1:]...) != nil {
			return nil
		}
		command := launchd.StopCommand(uid)
		if err := deps.RunCommand(ctx, command[0], command[1:]...); err != nil {
			return err
		}
		return waitForLaunchdUnload(ctx, deps)
	case "linux":
		err := deps.RunCommand(ctx, "systemctl", "--user", "stop", systemd.UnitName)
		if err == nil {
			return nil
		}
		// A unit that the user manager does not know is not installed, so nothing runs.
		check := systemd.CheckCommands()[0]
		if deps.RunCommand(ctx, check[0], check[1:]...) != nil {
			return nil
		}
		return err
	default:
		return fmt.Errorf("unsupported operating system %q", deps.GOOS)
	}
}
