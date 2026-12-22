package systemd_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

func TestPath(t *testing.T) {
	if got, want := systemd.Path("/home/tim"), "/home/tim/.config/systemd/user/action-runner-scaler.service"; got != want {
		t.Errorf("Path = %q, want %q", got, want)
	}
}

func TestCommands(t *testing.T) {
	if got, want := systemd.LoadCommand(), "systemctl --user daemon-reload && systemctl --user enable --now action-runner-scaler.service"; got != want {
		t.Errorf("LoadCommand = %q, want %q", got, want)
	}
	if got, want := systemd.RestartCommands(), [][]string{{"systemctl", "--user", "restart", "action-runner-scaler.service"}}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("RestartCommands = %v, want %v", got, want)
	}
	if got, want := systemd.CheckCommands(), [][]string{{"systemctl", "--user", "cat", "action-runner-scaler.service"}}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("CheckCommands = %v, want %v", got, want)
	}
}

// TestUnit checks the unit content.
func TestUnit(t *testing.T) {
	want := `[Unit]
Description=GitHub Actions runner scaler

[Service]
ExecStart=/opt/example/scaler run --config /etc/example/config.json
Restart=on-failure
RestartSec=30
KillMode=process
NoNewPrivileges=yes

[Install]
WantedBy=default.target
`
	if got, err := systemd.Unit("/opt/example/scaler", "/etc/example/config.json"); err != nil || got != want {
		t.Errorf("unit = %q %v, want %q", got, err, want)
	}
}

func TestUnitQuotingAndRefusals(t *testing.T) {
	got, err := systemd.Unit(`/opt/a"b/scaler`, "/etc/$x/config.json")
	if err != nil || !strings.Contains(got, `ExecStart=:"/opt/a\"b/scaler" run --config /etc/$x/config.json`) {
		t.Errorf("unit = %q %v", got, err)
	}
	for _, tc := range []struct{ binary, config, want string }{
		{"/opt/runner scaler", "/c", "binary path"},
		{"/b", "/etc/config\tfile.json", "config path"},
		{"/b", "/etc/%h/config.json", "config path"},
	} {
		if _, err := systemd.Unit(tc.binary, tc.config); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Unit(%q, %q) error = %v, want %q", tc.binary, tc.config, err, tc.want)
		}
	}
}
