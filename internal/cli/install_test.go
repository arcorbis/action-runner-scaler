package cli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
)

// TestInstall checks dependency injection, force handling and standard output.
func TestInstall(t *testing.T) {
	home := filepath.Join(t.TempDir(), "Service User")
	unit := filepath.Join(home, "Library", "LaunchAgents", "io.github.arcorbis.action-runner-scaler.plist")
	if err := os.MkdirAll(filepath.Dir(unit), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("old unit"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	deps := cli.Dependencies{
		Executable: func() (string, error) { return "/opt/example/link", nil },
		EvalSymlinks: func(path string) (string, error) {
			if path != "/opt/example/link" {
				t.Fatalf("EvalSymlinks path = %q, want /opt/example/link", path)
			}
			return "/opt/example/scaler", nil
		},
		UserHomeDir: func() (string, error) { return home, nil },
		GOOS:        "darwin",
		Getuid:      func() int { return 123 },
		Stdout:      &stdout,
	}
	args := []string{"install", "--config", "/etc/example/config.json", "--force"}
	if err := cli.Run(context.Background(), args, deps, &stderr); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "launchctl bootstrap gui/123 '"+unit+"'\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
	data, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"/opt/example/scaler", "/etc/example/config.json"} {
		if !strings.Contains(string(data), "<string>"+value+"</string>") {
			t.Errorf("plist does not contain %q", value)
		}
	}
}
