package cli

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/arcorbis/action-runner-scaler/internal/service"
	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

// startService loads the installed service. A loaded launch agent is left as it is.
func startService(ctx context.Context, args []string, deps Dependencies, stderr io.Writer) error {
	home, err := controlHome("start", args, deps, stderr)
	if err != nil {
		return err
	}
	switch deps.GOOS {
	case "darwin":
		wait := launchd.WaitCommand(deps.Getuid())
		if deps.RunCommand(ctx, wait[0], wait[1:]...) == nil {
			_, err := fmt.Fprintln(deps.Stdout, "already running")
			return err
		}
		bootstrap := launchdBootstrap(deps.Getuid(), home)
		if err := bootstrapLaunchd(ctx, deps, bootstrap, "the service did not start"); err != nil {
			return err
		}
	case "linux":
		if err := deps.RunCommand(ctx, "systemctl", "--user", "start", systemd.UnitName); err != nil {
			return fmt.Errorf("the service did not start: %w", err)
		}
	}
	_, err = fmt.Fprintln(deps.Stdout, "started")
	return err
}

// restartService stops the running service and starts it again. Busy runners keep their jobs and the new process adopts them.
func restartService(ctx context.Context, args []string, deps Dependencies, stderr io.Writer) error {
	if _, err := controlHome("restart", args, deps, stderr); err != nil {
		return err
	}
	home, err := checkRestart(ctx, deps)
	if err != nil {
		return fmt.Errorf("the service is not running; run start: %w", err)
	}
	commands, err := service.RestartCommands(deps.GOOS, deps.Getuid(), home)
	if err != nil {
		return err
	}
	if deps.GOOS == "darwin" {
		err = restartLaunchd(ctx, deps, commands[0], commands[1], "the service did not restart")
	} else {
		for _, command := range commands {
			if err = deps.RunCommand(ctx, command[0], command[1:]...); err != nil {
				err = fmt.Errorf("the service did not restart: %w", err)
				break
			}
		}
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(deps.Stdout, "restarted")
	return err
}

// controlHome parses a command without arguments and returns the home directory that holds the installed unit.
func controlHome(command string, args []string, deps Dependencies, stderr io.Writer) (string, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if flags.NArg() > 0 {
		return "", fmt.Errorf("%s takes no argument, got %q", command, flags.Arg(0))
	}
	switch deps.GOOS {
	case "darwin":
		if deps.Getuid() == 0 {
			return "", fmt.Errorf("run %s as the user who owns the launch agent", command)
		}
	case "linux":
	default:
		return "", fmt.Errorf("unsupported operating system %q", deps.GOOS)
	}
	home, err := deps.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate the home directory: %w", err)
	}
	if err := service.CheckServiceFile(deps.GOOS, home); err != nil {
		return "", fmt.Errorf("%w; run install --config <path> first", err)
	}
	return home, nil
}

func launchdBootstrap(uid int, home string) []string {
	return []string{"launchctl", "bootstrap", fmt.Sprintf("gui/%d", uid), launchd.Path(home)}
}
