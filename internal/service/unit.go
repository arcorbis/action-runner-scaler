package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

// UnitOptions describes the service unit and its target user.
type UnitOptions struct {
	// BinaryPath is the absolute path of the scaler executable.
	BinaryPath string
	// ConfigPath is the absolute path of the scaler configuration.
	ConfigPath string
	// Home is the user's home directory.
	Home string
	// OS is the target operating system.
	OS string
	// UID is the numeric user ID for the launchd GUI domain.
	UID int
	// Force permits replacement of an existing unit.
	Force bool
}

// ServiceFilePath returns the path of the plist or of the unit of a platform under a home directory.
func ServiceFilePath(goos, home string) (string, error) {
	switch goos {
	case "darwin":
		return launchd.Path(home), nil
	case "linux":
		return systemd.Path(home), nil
	default:
		return "", fmt.Errorf("unsupported operating system %q", goos)
	}
}

// WriteUnit writes the user service unit and returns the command that loads it.
func WriteUnit(options UnitOptions) (string, error) {
	if !filepath.IsAbs(options.BinaryPath) {
		return "", errors.New("binary path must be absolute")
	}
	if !filepath.IsAbs(options.ConfigPath) {
		return "", errors.New("config path must be absolute")
	}
	if !filepath.IsAbs(options.Home) {
		return "", errors.New("home directory must be absolute")
	}

	var unitPath, content, loadCommand, logDir string
	switch options.OS {
	case "darwin":
		unitPath = launchd.Path(options.Home)
		logDir = launchd.LogDir(options.Home)
		content = launchd.Plist(options.BinaryPath, options.ConfigPath, logDir)
		loadCommand = launchd.LoadCommand(options.UID, options.Home)
	case "linux":
		var err error
		content, err = systemd.Unit(options.BinaryPath, options.ConfigPath)
		if err != nil {
			return "", err
		}
		unitPath = systemd.Path(options.Home)
		loadCommand = systemd.LoadCommand()
	default:
		return "", fmt.Errorf("unsupported operating system %q", options.OS)
	}

	info, err := os.Stat(options.Home)
	if err != nil {
		return "", fmt.Errorf("access the home directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("home path %q is not a directory", options.Home)
	}
	if logDir != "" {
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			return "", fmt.Errorf("create the log directory: %w", err)
		}
	}
	if err := writeUnit(unitPath, content, options.Force); err != nil {
		return "", err
	}
	return loadCommand, nil
}

func writeUnit(path, content string, force bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create the unit directory: %w", err)
	}
	file, err := os.CreateTemp(dir, ".action-runner-scaler-*")
	if err != nil {
		return fmt.Errorf("create a temporary unit: %w", err)
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(content)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write the unit: %w", err)
	}
	if force {
		err = os.Rename(file.Name(), path)
	} else {
		// Linking publishes the complete file only if the destination is absent.
		err = os.Link(file.Name(), path)
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("unit %q already exists; use --force to replace it: %w", path, err)
		}
	}
	if err != nil {
		return fmt.Errorf("publish the unit: %w", err)
	}
	return nil
}
