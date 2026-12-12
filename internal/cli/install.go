package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/arcorbis/action-runner-scaler/internal/service"
)

// installService writes the user service unit for the configuration and prints the command that loads it.
func installService(args []string, deps Dependencies, stderr io.Writer) error {
	flags := flag.NewFlagSet("install", flag.ContinueOnError)
	flags.SetOutput(stderr)
	config := flags.String("config", "", "absolute path of the JSON configuration file")
	force := flags.Bool("force", false, "replace an existing service unit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("install takes no argument, got %q", flags.Arg(0))
	}
	if *config == "" {
		return errors.New("install needs --config <path>")
	}

	binary, err := deps.Executable()
	if err != nil {
		return fmt.Errorf("locate the executable: %w", err)
	}
	binary, err = deps.EvalSymlinks(binary)
	if err != nil {
		return fmt.Errorf("resolve the executable path: %w", err)
	}
	home, err := deps.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find the home directory: %w", err)
	}
	loadCommand, err := service.WriteUnit(service.UnitOptions{
		BinaryPath: binary,
		ConfigPath: *config,
		Home:       home,
		OS:         deps.GOOS,
		UID:        deps.Getuid(),
		Force:      *force,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(deps.Stdout, loadCommand)
	return err
}
