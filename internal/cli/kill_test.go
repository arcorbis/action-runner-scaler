package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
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
	mac := hostLabel + "-macos-abc01234"
	pod := newFakePodman(map[runner.ClassName][]string{
		"small":  {small, "other-host-small-abc01234", hostLabel + "-small-backup", hostLabel + "-small-abcdefgh", hostLabel + "-small-abc01234-copy"},
		"medium": {medium},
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
	if got := pod.Stopped(); !slices.Equal(got, []string{small, medium}) {
		t.Fatalf("Podman removed %v, want only this host's runners", got)
	}
	if got := vm.Stopped(); !slices.Equal(got, []string{mac}) {
		t.Fatalf("Tart removed %v, want only the runner clone", got)
	}
	if got := out.String(); got != "Stopped 2 runners\n" {
		t.Fatalf("output = %q, want the number of successful removals", got)
	}
}
