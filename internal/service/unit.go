package service

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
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

const (
	// LaunchAgentLabel is the launchd label of the service.
	LaunchAgentLabel = "io.github.arcorbis.action-runner-scaler"
	// SystemdUnitName is the name of the systemd user unit of the service.
	SystemdUnitName = "action-runner-scaler.service"
)

// LaunchAgentPath returns the path of the launch agent plist under a home directory.
func LaunchAgentPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", LaunchAgentLabel+".plist")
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
		unitPath = LaunchAgentPath(options.Home)
		logDir = filepath.Join(options.Home, "Library", "Logs", "action-runner-scaler")
		content = launchAgent(options, logDir)
		loadCommand = fmt.Sprintf("launchctl bootstrap gui/%d %s", options.UID, shellPath(unitPath))
	case "linux":
		var err error
		content, err = systemdUnit(options)
		if err != nil {
			return "", err
		}
		unitPath = filepath.Join(options.Home, ".config", "systemd", "user", SystemdUnitName)
		loadCommand = "systemctl --user daemon-reload && systemctl --user enable --now " + SystemdUnitName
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

func launchAgent(options UnitOptions, logDir string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>run</string>
    <string>--config</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>ThrottleInterval</key>
  <integer>30</integer>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, LaunchAgentLabel, xmlText(options.BinaryPath), xmlText(options.ConfigPath),
		xmlText(filepath.Join(logDir, "stdout.log")), xmlText(filepath.Join(logDir, "stderr.log")))
}

func xmlText(value string) string {
	var escaped strings.Builder
	xml.EscapeText(&escaped, []byte(value))
	return escaped.String()
}

func shellPath(path string) string {
	if strings.ContainsFunc(path, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-", r)
	}) {
		return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
	}
	return path
}

func systemdUnit(options UnitOptions) (string, error) {
	for _, input := range []struct{ name, path string }{
		{"binary path", options.BinaryPath},
		{"config path", options.ConfigPath},
	} {
		if strings.ContainsFunc(input.path, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || r == '%'
		}) {
			return "", fmt.Errorf("%s must not contain whitespace, control characters or %% on Linux", input.name)
		}
	}
	var prefix string
	if strings.Contains(options.BinaryPath, "$") || strings.Contains(options.ConfigPath, "$") {
		prefix = ":" // Disable systemd environment variable substitution.
	}
	return fmt.Sprintf(`[Unit]
Description=GitHub Actions runner scaler

[Service]
ExecStart=%s%s run --config %s
Restart=on-failure
RestartSec=30
NoNewPrivileges=yes

[Install]
WantedBy=default.target
`, prefix, systemdPath(options.BinaryPath), systemdPath(options.ConfigPath)), nil
}

func systemdPath(path string) string {
	if strings.ContainsAny(path, `\'"`) {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`
	}
	return path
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
