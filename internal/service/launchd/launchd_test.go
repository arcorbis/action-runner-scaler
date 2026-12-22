package launchd_test

import (
	"encoding/xml"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
)

func TestPath(t *testing.T) {
	want := "/Users/tim/Library/LaunchAgents/io.github.arcorbis.action-runner-scaler.plist"
	if got := launchd.Path("/Users/tim"); got != want {
		t.Errorf("Path = %q, want %q", got, want)
	}
	if got, want := launchd.LogDir("/Users/tim"), "/Users/tim/Library/Logs/action-runner-scaler"; got != want {
		t.Errorf("LogDir = %q, want %q", got, want)
	}
}

func TestLoadCommand(t *testing.T) {
	if got, want := launchd.LoadCommand(123, "/Users/tim"), "launchctl bootstrap gui/123 /Users/tim/Library/LaunchAgents/io.github.arcorbis.action-runner-scaler.plist"; got != want {
		t.Errorf("LoadCommand = %q, want %q", got, want)
	}
	if got, want := launchd.LoadCommand(123, "/Users/Service User"), "launchctl bootstrap gui/123 '/Users/Service User/Library/LaunchAgents/io.github.arcorbis.action-runner-scaler.plist'"; got != want {
		t.Errorf("LoadCommand = %q, want %q", got, want)
	}
}

func TestRestartCommands(t *testing.T) {
	got := launchd.RestartCommands(501, "/Users/tim")
	want := [][]string{
		{"launchctl", "bootout", "gui/501/io.github.arcorbis.action-runner-scaler"},
		{"launchctl", "bootstrap", "gui/501", "/Users/tim/Library/LaunchAgents/io.github.arcorbis.action-runner-scaler.plist"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("RestartCommands = %v, want %v", got, want)
	}
}

func TestWaitCommand(t *testing.T) {
	got := launchd.WaitCommand(501)
	want := []string{"launchctl", "print", "gui/501/io.github.arcorbis.action-runner-scaler"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("WaitCommand = %v, want %v", got, want)
	}
}

func TestCheckCommands(t *testing.T) {
	got, err := launchd.CheckCommands(501)
	want := [][]string{{"launchctl", "print", "gui/501/io.github.arcorbis.action-runner-scaler"}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("CheckCommands = %v %v, want %v", got, err, want)
	}
	if got, err = launchd.CheckCommands(0); err == nil || got != nil || !strings.Contains(err.Error(), "root") {
		t.Errorf("uid 0 = %v %v, want a refusal", got, err)
	}
}

// TestPlist checks the plist values.
func TestPlist(t *testing.T) {
	binary := "/opt/example & tools/scaler"
	config := "/etc/example/<config>.json"
	logDir := "/Users/tim/Library/Logs/action-runner-scaler"
	data := launchd.Plist(binary, config, logDir)
	var plist struct {
		XMLName xml.Name `xml:"plist"`
		Version string   `xml:"version,attr"`
		Dict    struct {
			Entries []struct {
				XMLName xml.Name
				Text    string   `xml:",chardata"`
				Strings []string `xml:"string"`
			} `xml:",any"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal([]byte(data), &plist); err != nil {
		t.Fatal(err)
	}
	if plist.Version != "1.0" {
		t.Errorf("plist version = %q, want 1.0", plist.Version)
	}
	values := make(map[string]any)
	entries := plist.Dict.Entries
	if len(entries)%2 != 0 {
		t.Fatalf("plist has %d dictionary entries, want key/value pairs", len(entries))
	}
	for i := 0; i < len(entries); i += 2 {
		key, value := entries[i], entries[i+1]
		if key.XMLName.Local != "key" {
			t.Fatalf("entry %d is %s, want key", i, key.XMLName.Local)
		}
		switch value.XMLName.Local {
		case "true", "false":
			values[key.Text] = value.XMLName.Local == "true"
		case "array":
			values[key.Text] = value.Strings
		case "string":
			values[key.Text] = value.Text
		case "integer":
			values[key.Text] = "integer " + value.Text
		default:
			t.Fatalf("unexpected plist value %s for %s", value.XMLName.Local, key.Text)
		}
	}
	want := map[string]any{
		"Label":               "io.github.arcorbis.action-runner-scaler",
		"ProgramArguments":    []string{binary, "run", "--config", config},
		"RunAtLoad":           true,
		"KeepAlive":           true,
		"AbandonProcessGroup": true,
		"ThrottleInterval":    "integer 30",
		"StandardOutPath":     filepath.Join(logDir, "stdout.log"),
		"StandardErrorPath":   filepath.Join(logDir, "stderr.log"),
	}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("plist values = %#v, want %#v", values, want)
	}
}
