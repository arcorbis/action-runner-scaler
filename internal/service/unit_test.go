package service_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/service"
)

// TestLaunchAgent checks the plist values, permissions and load command.
func TestLaunchAgent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Service User")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	binary := "/opt/example & tools/scaler"
	config := "/etc/example/<config>.json"
	unitDir := filepath.Join(home, "Library", "LaunchAgents")
	unit := filepath.Join(unitDir, "io.github.arcorbis.action-runner-scaler.plist")
	logDir := filepath.Join(home, "Library", "Logs", "action-runner-scaler")

	command, err := service.WriteUnit(service.UnitOptions{BinaryPath: binary, ConfigPath: config, Home: home, OS: "darwin", UID: 123})
	if err != nil {
		t.Fatal(err)
	}
	if want := "launchctl bootstrap gui/123 '" + unit + "'"; command != want {
		t.Errorf("load command = %q, want %q", command, want)
	}
	if data := readUnit(t, unit); !strings.Contains(data, "<string>"+logDir+"/stdout.log</string>") || !strings.Contains(data, "&amp; tools") {
		t.Errorf("plist = %q, want the log path and the escaped binary", data)
	}
	checkMode(t, unitDir, 0o700)
	checkMode(t, logDir, 0o700)
	checkMode(t, unit, 0o600)
}

// TestSystemdUnit checks the unit content, permissions and load command.
func TestSystemdUnit(t *testing.T) {
	home := t.TempDir()
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unit := filepath.Join(unitDir, "action-runner-scaler.service")
	command, err := service.WriteUnit(service.UnitOptions{BinaryPath: "/opt/example/scaler", ConfigPath: "/etc/example/config.json", Home: home, OS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "systemctl --user daemon-reload && systemctl --user enable --now action-runner-scaler.service"; command != want {
		t.Errorf("load command = %q, want %q", command, want)
	}
	if data := readUnit(t, unit); !strings.Contains(data, "ExecStart=/opt/example/scaler run --config /etc/example/config.json\n") {
		t.Errorf("unit = %q, want the ExecStart", data)
	}
	checkMode(t, unitDir, 0o700)
	checkMode(t, unit, 0o600)
}

// TestInvalidOptions checks that invalid inputs are rejected before creating directories.
func TestInvalidOptions(t *testing.T) {
	for _, tc := range []struct {
		name, binary, config, os, want string
	}{
		{"relative binary", "bin/scaler", "/etc/config.json", "darwin", "binary path"},
		{"relative config", "/opt/scaler", "config.json", "linux", "config path"},
		{"binary with whitespace", "/opt/runner scaler", "/etc/config.json", "linux", "binary path"},
		{"config with whitespace", "/opt/scaler", "/etc/config\tfile.json", "linux", "config path"},
		{"config with percent", "/opt/scaler", "/etc/%h/config.json", "linux", "config path"},
		{"unknown OS", "/opt/scaler", "/etc/config.json", "windows", "windows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			_, err := service.WriteUnit(service.UnitOptions{BinaryPath: tc.binary, ConfigPath: tc.config, Home: home, OS: tc.os})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Write error = %v, want %q", err, tc.want)
			}
			if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
				t.Errorf("home entries = %v, error = %v, want empty directory", entries, err)
			}
		})
	}
}

// TestExistingUnit checks refusal without force and replacement with force.
func TestExistingUnit(t *testing.T) {
	home := t.TempDir()
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unit := filepath.Join(unitDir, "action-runner-scaler.service")
	if err := os.MkdirAll(unitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("old unit"), 0o644); err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(unit)
	if err != nil {
		t.Fatal(err)
	}
	options := service.UnitOptions{BinaryPath: "/opt/scaler", ConfigPath: "/etc/config.json", Home: home, OS: "linux"}
	if _, err := service.WriteUnit(options); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Errorf("Write error = %v, want --force", err)
	}
	if got := readUnit(t, unit); got != "old unit" {
		t.Errorf("unit = %q, want old unit", got)
	}
	options.Force = true
	if _, err := service.WriteUnit(options); err != nil {
		t.Fatal(err)
	}
	if got := readUnit(t, unit); !strings.Contains(got, "ExecStart=/opt/scaler run --config /etc/config.json\n") {
		t.Errorf("unit = %q, want new ExecStart", got)
	}
	info := checkMode(t, unit, 0o600)
	if os.SameFile(old, info) {
		t.Error("replacement reused the old file")
	}
	if entries, err := os.ReadDir(unitDir); err != nil || len(entries) != 1 {
		t.Errorf("unit directory entries = %v, error = %v, want just the unit", entries, err)
	}
}

func readUnit(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func checkMode(t *testing.T, path string, want os.FileMode) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode of %s = %04o, want %04o", path, got, want)
	}
	return info
}
