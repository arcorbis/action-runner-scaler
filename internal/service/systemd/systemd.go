// Package systemd holds what is specific to Linux: the systemd user unit, its path and the systemctl commands.
package systemd

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
)

// UnitName is the name of the systemd user unit of the service.
const UnitName = "action-runner-scaler.service"

// Path returns the path of the user unit under a home directory.
func Path(home string) string {
	return filepath.Join(home, ".config", "systemd", "user", UnitName)
}

// LoadCommand returns the command that loads and starts the unit.
func LoadCommand() string {
	return "systemctl --user daemon-reload && systemctl --user enable --now " + UnitName
}

// RestartCommands returns the commands that restart the unit, in the order to run them.
func RestartCommands() [][]string {
	return [][]string{{"systemctl", "--user", "restart", UnitName}}
}

// CheckCommands returns the read-only commands that succeed only when the user manager knows the unit.
func CheckCommands() [][]string {
	return [][]string{{"systemctl", "--user", "cat", UnitName}}
}

// Unit returns the content of the user unit.
func Unit(binaryPath, configPath string) (string, error) {
	for _, input := range []struct{ name, path string }{
		{"binary path", binaryPath},
		{"config path", configPath},
	} {
		if strings.ContainsFunc(input.path, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || r == '%'
		}) {
			return "", fmt.Errorf("%s must not contain whitespace, control characters or %% on Linux", input.name)
		}
	}
	var prefix string
	if strings.Contains(binaryPath, "$") || strings.Contains(configPath, "$") {
		prefix = ":" // Disable systemd environment variable substitution.
	}
	return fmt.Sprintf(`[Unit]
Description=GitHub Actions runner scaler

[Service]
ExecStart=%s%s run --config %s
Restart=on-failure
RestartSec=30
KillMode=process
NoNewPrivileges=yes

[Install]
WantedBy=default.target
`, prefix, execPath(binaryPath), execPath(configPath)), nil
}

func execPath(path string) string {
	if strings.ContainsAny(path, `\'"`) {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`
	}
	return path
}
