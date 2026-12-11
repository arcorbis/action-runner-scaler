package podman_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

const repairImage = "registry.invalid/runner:1"

var _ scaler.Repairer = (*podman.Runtime)(nil)

func repairArguments(t *testing.T, r *rig) [][]string {
	t.Helper()
	var got [][]string
	for _, call := range podmantest.ReadCalls(t, r.record) {
		got = append(got, call.Arguments)
	}
	return got
}

func TestRepairChecksTheStorageThenPullsTheImage(t *testing.T) {
	r := newRig(t)
	r.runtime.Repair(context.Background(), repairImage)
	want := [][]string{{"system", "check", "--repair"}, {"pull", repairImage}}
	if got := repairArguments(t, r); !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	logs := r.logs.String()
	for _, command := range []string{"podman system check --repair", "podman pull " + repairImage} {
		if !strings.Contains(logs, "repair step done") || !strings.Contains(logs, command) {
			t.Errorf("logs lack the done step %q: %s", command, logs)
		}
	}
}

func TestARepairFailureIsLoggedAndTheNextStepRuns(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, podmantest.Exit+"=125", podmantest.Stderr+"=storage-0f3a9c71")
	r.runtime.Repair(context.Background(), repairImage)
	if got := len(repairArguments(t, r)); got != 2 {
		t.Fatalf("%d calls, want both steps after a failure", got)
	}
	var failures int
	for _, line := range strings.Split(r.logs.String(), "\n") {
		if !strings.Contains(line, "storage-0f3a9c71") {
			continue
		}
		failures++
		if !strings.Contains(line, "level=WARN") {
			t.Errorf("repair failure logged below WARN: %q", line)
		}
	}
	if failures != 2 {
		t.Fatalf("%d failures logged, want 2: %s", failures, r.logs.String())
	}
}
