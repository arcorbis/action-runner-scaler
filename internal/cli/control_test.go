package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

const agentTarget = "gui/501/io.github.arcorbis.action-runner-scaler"

// controlHarness records service commands and answers them with results.
type controlHarness struct {
	deps     cli.Dependencies
	home     string
	stdout   bytes.Buffer
	commands []string
	runs     map[string]int
	results  func(command string, run int) error
}

func newControlHarness(t *testing.T, goos string, unit bool) *controlHarness {
	t.Helper()
	h := &controlHarness{home: t.TempDir(), runs: make(map[string]int)}
	if unit {
		for _, file := range []string{launchd.Path(h.home), systemd.Path(h.home)} {
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("unit"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	h.deps = cli.Dependencies{
		GOOS:        goos,
		Getuid:      func() int { return 501 },
		UserHomeDir: func() (string, error) { return h.home, nil },
		Stdout:      &h.stdout,
		RunCommand: func(_ context.Context, name string, args ...string) error {
			command := strings.Join(append([]string{name}, args...), " ")
			h.commands = append(h.commands, command)
			h.runs[command]++
			if h.results != nil {
				return h.results(command, h.runs[command])
			}
			return nil
		},
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
	return h
}

func (h *controlHarness) run(t *testing.T, args ...string) error {
	t.Helper()
	return cli.Run(t.Context(), args, h.deps, io.Discard)
}

func TestStartLoadsTheLaunchAgent(t *testing.T) {
	h := newControlHarness(t, "darwin", true)
	h.results = func(command string, _ int) error {
		if strings.HasPrefix(command, "launchctl print") {
			return errors.New("not loaded")
		}
		return nil
	}
	if err := h.run(t, "start"); err != nil {
		t.Fatal(err)
	}
	want := []string{"launchctl print " + agentTarget, "launchctl bootstrap gui/501 " + launchd.Path(h.home)}
	if !slices.Equal(h.commands, want) {
		t.Fatalf("commands = %v, want %v", h.commands, want)
	}
	if got := h.stdout.String(); got != "started\n" {
		t.Fatalf("output = %q", got)
	}
}

func TestStartLeavesALoadedAgentAlone(t *testing.T) {
	h := newControlHarness(t, "darwin", true)
	if err := h.run(t, "start"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"launchctl print " + agentTarget}; !slices.Equal(h.commands, want) {
		t.Fatalf("commands = %v, want %v", h.commands, want)
	}
	if got := h.stdout.String(); got != "already running\n" {
		t.Fatalf("output = %q", got)
	}
}

func TestStartRetriesTheBootstrap(t *testing.T) {
	h := newControlHarness(t, "darwin", true)
	h.results = func(command string, run int) error {
		if strings.HasPrefix(command, "launchctl print") || (strings.HasPrefix(command, "launchctl bootstrap") && run == 1) {
			return errors.New("busy")
		}
		return nil
	}
	if err := h.run(t, "start"); err != nil {
		t.Fatal(err)
	}
	if got := h.runs["launchctl bootstrap gui/501 "+launchd.Path(h.home)]; got != 2 {
		t.Fatalf("bootstrap runs = %d, want 2", got)
	}
}

func TestStartStartsTheSystemdUnit(t *testing.T) {
	h := newControlHarness(t, "linux", true)
	if err := h.run(t, "start"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"systemctl --user start action-runner-scaler.service"}; !slices.Equal(h.commands, want) {
		t.Fatalf("commands = %v, want %v", h.commands, want)
	}
	if got := h.stdout.String(); got != "started\n" {
		t.Fatalf("output = %q", got)
	}
}

func TestStartWithoutAUnitNamesInstall(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			h := newControlHarness(t, goos, false)
			err := h.run(t, "start")
			if err == nil || !strings.Contains(err.Error(), "install --config") {
				t.Fatalf("error = %v, want the install command", err)
			}
			if len(h.commands) != 0 {
				t.Fatalf("commands = %v, want none", h.commands)
			}
		})
	}
}

func TestStartRefusesRootOnDarwin(t *testing.T) {
	h := newControlHarness(t, "darwin", true)
	h.deps.Getuid = func() int { return 0 }
	if err := h.run(t, "start"); err == nil || len(h.commands) != 0 {
		t.Fatalf("error = %v, commands = %v, want a refusal", err, h.commands)
	}
}

func TestRestartReloadsTheLaunchAgent(t *testing.T) {
	h := newControlHarness(t, "darwin", true)
	prints := 0
	h.results = func(command string, _ int) error {
		if strings.HasPrefix(command, "launchctl print") {
			prints++
			if prints > 1 {
				return errors.New("unloaded")
			}
		}
		return nil
	}
	if err := h.run(t, "restart"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"launchctl print " + agentTarget,
		"launchctl bootout " + agentTarget,
		"launchctl print " + agentTarget,
		"launchctl bootstrap gui/501 " + launchd.Path(h.home),
	}
	if !slices.Equal(h.commands, want) {
		t.Fatalf("commands = %v, want %v", h.commands, want)
	}
	if got := h.stdout.String(); got != "restarted\n" {
		t.Fatalf("output = %q", got)
	}
}

func TestRestartRestartsTheSystemdUnit(t *testing.T) {
	h := newControlHarness(t, "linux", true)
	if err := h.run(t, "restart"); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl --user cat action-runner-scaler.service", "systemctl --user restart action-runner-scaler.service"}
	if !slices.Equal(h.commands, want) {
		t.Fatalf("commands = %v, want %v", h.commands, want)
	}
}

func TestRestartOfAnUnloadedAgentNamesStart(t *testing.T) {
	h := newControlHarness(t, "darwin", true)
	h.results = func(command string, _ int) error {
		if strings.HasPrefix(command, "launchctl print") {
			return errors.New("not loaded")
		}
		return nil
	}
	err := h.run(t, "restart")
	if err == nil || !strings.Contains(err.Error(), "start") {
		t.Fatalf("error = %v, want the start command", err)
	}
	if slices.ContainsFunc(h.commands, func(c string) bool { return strings.Contains(c, "bootout") }) {
		t.Fatalf("commands = %v, want no bootout", h.commands)
	}
}

func TestStartAndRestartTakeNoArgument(t *testing.T) {
	for _, command := range []string{"start", "restart"} {
		h := newControlHarness(t, "linux", true)
		if err := h.run(t, command, "extra"); err == nil || len(h.commands) != 0 {
			t.Fatalf("%s: error = %v, commands = %v", command, err, h.commands)
		}
	}
}

func TestStopRemovesRunnersWhenTheAgentIsNotLoaded(t *testing.T) {
	name := hostLabel + "-small-abc01234"
	pod := newFakePodman(map[runner.ClassName][]string{"small": {name}})
	var calls []string
	deps := cli.Dependencies{
		GOOS:   "darwin",
		Getuid: func() int { return 501 },
		RunCommand: func(_ context.Context, name string, args ...string) error {
			call := strings.Join(append([]string{name}, args...), " ")
			calls = append(calls, call)
			if strings.HasPrefix(call, "launchctl print") {
				return errors.New("not loaded")
			}
			return errors.New("unexpected " + call)
		},
		Sleep:     func(context.Context, time.Duration) error { return nil },
		NewPodman: func(string, []string, *slog.Logger, podman.Recorder) (cli.Podman, error) { return pod, nil },
		Stdout:    io.Discard,
	}
	path := writeConfig(t, "/unused/app-key", map[string]int{"small": 1}, "")
	if err := cli.Run(t.Context(), []string{"stop", "--config", path, "--force"}, deps, io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := []string{"launchctl print " + agentTarget}; !slices.Equal(calls, want) {
		t.Fatalf("service calls = %v, want %v", calls, want)
	}
	if got := pod.Stopped(); !slices.Equal(got, []string{name}) {
		t.Fatalf("stopped runners = %v, want %s", got, name)
	}
}

func TestStopRemovesRunnersWhenTheUnitIsNotInstalled(t *testing.T) {
	name := hostLabel + "-small-abc01234"
	pod := newFakePodman(map[runner.ClassName][]string{"small": {name}})
	var calls []string
	deps := cli.Dependencies{
		GOOS: "linux",
		RunCommand: func(_ context.Context, name string, args ...string) error {
			calls = append(calls, strings.Join(append([]string{name}, args...), " "))
			return errors.New("unit not found")
		},
		NewPodman: func(string, []string, *slog.Logger, podman.Recorder) (cli.Podman, error) { return pod, nil },
		Stdout:    io.Discard,
	}
	path := writeConfig(t, "/unused/app-key", map[string]int{"small": 1}, "")
	if err := cli.Run(t.Context(), []string{"stop", "--config", path, "--force"}, deps, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl --user stop action-runner-scaler.service", "systemctl --user cat action-runner-scaler.service"}
	if !slices.Equal(calls, want) {
		t.Fatalf("service calls = %v, want %v", calls, want)
	}
	if got := pod.Stopped(); !slices.Equal(got, []string{name}) {
		t.Fatalf("stopped runners = %v, want %s", got, name)
	}
}

func TestStopFailsWhenAnInstalledUnitDoesNotStop(t *testing.T) {
	deps := cli.Dependencies{
		GOOS: "linux",
		RunCommand: func(_ context.Context, name string, args ...string) error {
			if slices.Contains(args, "stop") {
				return errors.New("stop refused")
			}
			return nil
		},
		NewPodman: func(string, []string, *slog.Logger, podman.Recorder) (cli.Podman, error) {
			t.Fatal("Podman accessed while the unit still runs")
			return nil, nil
		},
		Stdout: io.Discard,
	}
	path := writeConfig(t, "/unused/app-key", map[string]int{"small": 1}, "")
	err := cli.Run(t.Context(), []string{"stop", "--config", path, "--force"}, deps, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "stop refused") {
		t.Fatalf("error = %v, want the stop failure", err)
	}
}
