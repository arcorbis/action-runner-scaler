package podman_test

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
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
	r.runtime.Repair(context.Background(), "small", repairImage)
	want := [][]string{{"system", "check", "--repair"}, {"pull", repairImage}}
	if got := repairArguments(t, r); !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	r.logs.CheckAll(t, repairImage)
	if got := repairSteps(r.logs.Events("repair.step.done")); !slices.Equal(got, []string{"system_check", "pull"}) {
		t.Fatalf("done steps = %q, want system_check then pull", got)
	}
}

func TestARepairFailureIsLoggedAndTheNextStepRuns(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, podmantest.Exit+"=125", podmantest.Stderr+"=storage-0f3a9c71")
	r.runtime.Repair(context.Background(), "small", repairImage)
	if got := len(repairArguments(t, r)); got != 2 {
		t.Fatalf("%d calls, want both steps after a failure", got)
	}
	r.logs.CheckAll(t, repairImage)
	failures := r.logs.Events("repair.step.failed")
	if got := repairSteps(failures); !slices.Equal(got, []string{"system_check", "pull"}) {
		t.Fatalf("failed steps = %q, want system_check then pull", got)
	}
	for _, failure := range failures {
		if failure.Level != slog.LevelError {
			t.Errorf("repair failure logged at %s, want ERROR", failure.Level)
		}
		if got := failure.Attributes["exception.stacktrace"].String(); got != "*fmt.wrapError\n*exec.ExitError" {
			t.Errorf("repair failure trace = %q, want the wrapper and the exit error", got)
		}
	}
	if strings.Contains(r.logs.String(), "storage-0f3a9c71") {
		t.Errorf("the log holds the error output of podman: %s", r.logs)
	}
}

// repairSteps returns the class-checked step of each record: a record of another class gives an empty step.
func repairSteps(records []loggingtest.Record) []string {
	var steps []string
	for _, record := range records {
		if record.Attributes["runner.class"].String() != "small" {
			steps = append(steps, "")
			continue
		}
		steps = append(steps, record.Attributes["runner.repair.step"].String())
	}
	return steps
}
