package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/runner/runnertest"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

func TestKillAllRequiresForce(t *testing.T) {
	deps := cli.Dependencies{NewPodman: func(string, []string, *slog.Logger, podman.Recorder) (cli.Podman, error) {
		t.Fatal("kill-all accessed Podman without --force")
		return nil, nil
	}}
	path := writeConfig(t, "/unused/app-key", map[string]int{"small": 1}, "")
	err := cli.Run(context.Background(), []string{"kill-all", "--config", path}, deps, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "requires --force") {
		t.Fatalf("error = %v, want explicit confirmation", err)
	}
}

func TestKillAllStopsOnlyRunnersOfTheConfiguredHost(t *testing.T) {
	small := hostLabel + "-small-abc01234"
	medium := hostLabel + "-medium-abc01234"
	// The configuration does not list xsmall-hm: a runner of a class no longer served is removed too.
	unlisted := hostLabel + "-xsmall-hm-abc01234"
	mac := hostLabel + "-macos-abc01234"
	pod := newFakePodman(map[runner.ClassName][]string{
		"small":     {small, "other-host-small-abc01234", hostLabel + "-small-backup", hostLabel + "-small-abcdefgh", hostLabel + "-small-abc01234-copy"},
		"medium":    {medium},
		"xsmall-hm": {unlisted},
	})
	base := hostLabel + "-macos-ffffffff"
	vm := &runnertest.Runtime{Leftovers: []string{mac, base, hostLabel + "-macos-base"}}
	pod.Runtime.StopErr = map[string]error{small: errors.New("private backend detail")}
	var out bytes.Buffer
	deps := cli.Dependencies{
		NewPodman: func(string, []string, *slog.Logger, podman.Recorder) (cli.Podman, error) { return pod, nil },
		NewTart:   func(tart.Config, *slog.Logger, tart.Recorder) (runner.Runtime, error) { return vm, nil },
		Stdout:    &out,
	}
	path := writeMacOSConfig(t, "/unused/app-key", map[string]int{"small": 1, "medium": 1}, "")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.ReplaceAll(content, []byte(macOSBackend["image"].(string)), []byte(base)), 0o600); err != nil {
		t.Fatal(err)
	}
	err = cli.Run(context.Background(), []string{"kill-all", "--config", path, "--force"}, deps, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "stop small runner abc01234") || strings.Contains(err.Error(), "private backend detail") {
		t.Fatalf("error = %v, want the failed runner without backend details", err)
	}
	if got := pod.Stopped(); !slices.Equal(got, []string{unlisted, small, medium}) {
		t.Fatalf("Podman removed %v, want only this host's runners", got)
	}
	if got := vm.Stopped(); !slices.Equal(got, []string{mac}) {
		t.Fatalf("Tart removed %v, want only the runner clone", got)
	}
	if got := out.String(); got != "Stopped 3 runners\n" {
		t.Fatalf("output = %q, want the number of successful removals", got)
	}
}

func TestStopWaitsForLaunchdBeforeRemovingRunners(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		t.Run(fmt.Sprint(stopped), func(t *testing.T) {
			name := hostLabel + "-small-abc01234"
			pod := newFakePodman(map[runner.ClassName][]string{"small": {name}})
			var calls []string
			var sleeps int
			deps := cli.Dependencies{
				GOOS:   "darwin",
				Getuid: func() int { return 501 },
				RunCommand: func(_ context.Context, name string, args ...string) error {
					call := strings.Join(append([]string{name}, args...), " ")
					calls = append(calls, call)
					if len(calls) == 1 {
						return nil
					}
					if !stopped {
						return errors.New("bootout failed")
					}
					if sleeps == 1 {
						return errors.New("unloaded")
					}
					return nil
				},
				Sleep: func(context.Context, time.Duration) error { sleeps++; return nil },
				NewPodman: func(string, []string, *slog.Logger, podman.Recorder) (cli.Podman, error) {
					if !stopped || sleeps != 1 {
						t.Fatal("Podman accessed before service unloaded")
					}
					return pod, nil
				},
				Stdout: io.Discard,
			}
			path := writeConfig(t, "/unused/app-key", map[string]int{"small": 1}, "")
			err := cli.Run(t.Context(), []string{"stop", "--config", path, "--force"}, deps, io.Discard)
			if !stopped {
				if err == nil || !strings.Contains(err.Error(), "bootout failed") || len(calls) != 2 {
					t.Fatalf("failed stop: error = %v, calls = %v", err, calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			target := " gui/501/io.github.arcorbis.action-runner-scaler"
			if want := []string{"launchctl print" + target, "launchctl bootout" + target, "launchctl print" + target, "launchctl print" + target}; !slices.Equal(calls, want) {
				t.Errorf("service calls = %v, want %v", calls, want)
			}
			if got := pod.Stopped(); !slices.Equal(got, []string{name}) {
				t.Errorf("stopped runners = %v, want %s", got, name)
			}
		})
	}
}

func TestStopLeavesAStoppedPodmanMachineStopped(t *testing.T) {
	h := newHarness()
	h.deps.GOOS = "linux"
	h.podman.Commands.State = podmantest.Stopped
	h.deps.RunCommand = func(_ context.Context, name string, args ...string) error {
		if name != "systemctl" || !slices.Equal(args, []string{"--user", "stop", "action-runner-scaler.service"}) {
			t.Fatalf("unexpected command: %s %v", name, args)
		}
		return nil
	}
	h.existing["small"] = []string{hostLabel + "-small-abc01234"}
	path := writeConfig(t, "/unused/app-key", map[string]int{"small": 1}, "test-machine")
	if err := cli.Run(t.Context(), []string{"stop", "--config", path, "--force"}, h.deps, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := h.podman.Commands.Calls(); !slices.Equal(got, []string{"machine inspect --format {{.State}} test-machine"}) {
		t.Errorf("Podman calls = %v, want only machine inspect", got)
	}
	if got := h.podman.Stopped(); len(got) != 0 {
		t.Errorf("removed runners from a stopped machine: %v", got)
	}
}
