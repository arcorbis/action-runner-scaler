package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/service"
	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
)

// updateService replaces the running binary with a verified release and restarts the service.
func updateService(ctx context.Context, args []string, deps Dependencies, stderr io.Writer) error {
	flags := flag.NewFlagSet("update", flag.ContinueOnError)
	flags.SetOutput(stderr)
	version := flags.String("version", "", "release tag to install, of the form vX.Y.Z; the latest release by default")
	noRestart := flags.Bool("no-restart", false, "leave the service running the old binary")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("update takes no argument, got %q", flags.Arg(0))
	}

	if err := service.ValidVersion(*version); err != nil {
		return err
	}
	binary, err := deps.Executable()
	if err != nil {
		return fmt.Errorf("locate the executable: %w", err)
	}
	binary, err = deps.EvalSymlinks(binary)
	if err != nil {
		return fmt.Errorf("resolve the executable path: %w", err)
	}
	provenance := deps.Provenance
	if provenance == nil {
		provenance = &service.Sigstore{Client: deps.HTTPClient, APIBase: deps.APIBase, Version: deps.Version, Trust: deps.TrustedMaterial}
	}
	var home string
	if !*noRestart {
		if home, err = checkRestart(ctx, deps); err != nil {
			return fmt.Errorf("nothing installed: the service cannot be restarted by this user: %w", err)
		}
	}
	result, err := service.Update(ctx, service.UpdateConfig{
		Client:     deps.HTTPClient,
		APIBase:    deps.APIBase,
		Version:    deps.Version,
		Requested:  *version,
		GOOS:       deps.GOOS,
		GOARCH:     deps.GOARCH,
		TargetPath: binary,
		Provenance: provenance,
	})
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	if !result.Updated {
		_, err = fmt.Fprintf(deps.Stdout, "already at %s\n", result.Tag)
		return err
	}
	if _, err := fmt.Fprintf(deps.Stdout, "updated %s -> %s\n", deps.Version, result.Tag); err != nil {
		return err
	}
	if *noRestart {
		return nil
	}
	commands, err := service.RestartCommands(deps.GOOS, deps.Getuid(), home)
	if err != nil {
		return fmt.Errorf("the binary is installed but the service did not restart: %w", err)
	}
	if deps.GOOS == "darwin" {
		return restartLaunchd(ctx, deps, commands[0], commands[1], "the binary is installed but the service did not restart")
	}
	for i, command := range commands {
		if err := deps.RunCommand(ctx, command[0], command[1:]...); err != nil {
			pending := make([]string, 0, len(commands)-i)
			for _, rest := range commands[i:] {
				pending = append(pending, strings.Join(rest, " "))
			}
			return fmt.Errorf("the binary is installed but the service did not restart; run %q: %w", strings.Join(pending, " && "), err)
		}
	}
	return nil
}

// restartLaunchd boots the agent out, waits until launchd has unloaded it, then boots it in again.
// launchd can still hold the agent after bootout returns, and a bootstrap run then fails, so bootstrap is retried.
func restartLaunchd(ctx context.Context, deps Dependencies, bootout, bootstrap []string, failure string) error {
	bootstrapLine := strings.Join(bootstrap, " ")
	if err := deps.RunCommand(ctx, bootout[0], bootout[1:]...); err != nil {
		return fmt.Errorf("%s; run %q: %w", failure,
			strings.Join(bootout, " ")+" && "+bootstrapLine, err)
	}
	if err := waitForLaunchdUnload(ctx, deps); err != nil {
		return fmt.Errorf("%s: %w; run %q", failure, err, bootstrapLine)
	}
	return bootstrapLaunchd(ctx, deps, bootstrap, failure)
}

// bootstrapLaunchd loads the agent, retrying while launchd still holds an earlier instance.
func bootstrapLaunchd(ctx context.Context, deps Dependencies, bootstrap []string, failure string) error {
	for try := 1; ; try++ {
		err := deps.RunCommand(ctx, bootstrap[0], bootstrap[1:]...)
		if err == nil {
			return nil
		}
		if try == launchd.BootstrapTries {
			return fmt.Errorf("%s; run %q: %w", failure, strings.Join(bootstrap, " "), err)
		}
		if err := deps.Sleep(ctx, launchd.BootstrapRetryDelay); err != nil {
			return fmt.Errorf("retry the bootstrap: %w", err)
		}
	}
}

func waitForLaunchdUnload(ctx context.Context, deps Dependencies) error {
	wait := launchd.WaitCommand(deps.Getuid())
	for waited := time.Duration(0); ; waited += launchd.PollInterval {
		if err := deps.RunCommand(ctx, wait[0], wait[1:]...); err != nil {
			return ctx.Err()
		}
		if waited >= launchd.UnloadWait {
			return fmt.Errorf("the agent did not unload within %s", launchd.UnloadWait)
		}
		if err := deps.Sleep(ctx, launchd.PollInterval); err != nil {
			return fmt.Errorf("wait for the agent to unload: %w", err)
		}
	}
}

// checkRestart proves with read-only checks that this user can restart the service and returns the home directory.
func checkRestart(ctx context.Context, deps Dependencies) (string, error) {
	home, err := deps.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate the home directory: %w", err)
	}
	checks, err := service.RestartChecks(deps.GOOS, deps.Getuid(), home)
	if err != nil {
		return "", err
	}
	if err := service.CheckServiceFile(deps.GOOS, home); err != nil {
		return "", err
	}
	for _, check := range checks {
		if err := deps.RunCommand(ctx, check[0], check[1:]...); err != nil {
			return "", fmt.Errorf("%q: %w", strings.Join(check, " "), err)
		}
	}
	return home, nil
}
