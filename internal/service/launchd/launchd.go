// Package launchd holds what is specific to macOS: the launch agent plist, its path and the launchctl commands.
package launchd

import (
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Label is the launchd label of the service.
const Label = "io.github.arcorbis.action-runner-scaler"

// UnloadWait is the longest time an update waits for launchd to unload the agent after bootout.
// PollInterval is the time between two checks of the agent.
// BootstrapTries is the number of bootstrap runs, and BootstrapRetryDelay the time between two of them.
const (
	UnloadWait          = 10 * time.Second
	PollInterval        = 500 * time.Millisecond
	BootstrapTries      = 3
	BootstrapRetryDelay = 2 * time.Second
)

// Path returns the path of the launch agent plist under a home directory.
func Path(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", Label+".plist")
}

// LogDir returns the directory of the service logs under a home directory.
func LogDir(home string) string {
	return filepath.Join(home, "Library", "Logs", "action-runner-scaler")
}

// LoadCommand returns the command that loads the plist of a home directory into the GUI domain of a user.
func LoadCommand(uid int, home string) string {
	return fmt.Sprintf("launchctl bootstrap gui/%d %s", uid, shellPath(Path(home)))
}

// StopCommand returns the command that unloads the user agent.
func StopCommand(uid int) []string {
	return []string{"launchctl", "bootout", fmt.Sprintf("gui/%d/%s", uid, Label)}
}

// RestartCommands returns the commands that unload and load the agent again, in the order to run them.
// launchd keeps the code requirement of the binary it loaded and refuses a replaced binary on kickstart.
func RestartCommands(uid int, home string) [][]string {
	domain := fmt.Sprintf("gui/%d", uid)
	return [][]string{
		StopCommand(uid),
		{"launchctl", "bootstrap", domain, Path(home)},
	}
}

// WaitCommand returns the command that succeeds while launchd holds the agent in the GUI domain of a user.
func WaitCommand(uid int) []string {
	return []string{"launchctl", "print", fmt.Sprintf("gui/%d/%s", uid, Label)}
}

// CheckCommands returns the read-only commands that succeed only when the GUI domain of the user holds the loaded agent.
// Root is refused: it targets the gui/0 domain, not the agent of its owner.
func CheckCommands(uid int) ([][]string, error) {
	if uid == 0 {
		return nil, errors.New("root manages the gui/0 domain, not the launch agent of its owner; run update as the user who owns the agent")
	}
	return [][]string{{"launchctl", "print", fmt.Sprintf("gui/%d/%s", uid, Label)}}, nil
}

// Plist returns the content of the launch agent plist.
func Plist(binaryPath, configPath, logDir string) string {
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
  <key>AbandonProcessGroup</key>
  <true/>
  <key>ThrottleInterval</key>
  <integer>30</integer>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, Label, xmlText(binaryPath), xmlText(configPath),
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
