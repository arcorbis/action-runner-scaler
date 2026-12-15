package podman_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
)

var (
	_ podman.Recorder = (*metrics.Registry)(nil)
	_ metrics.Machine = (*podman.Machine)(nil)
)

// compare fails the test when the named metrics of the registry differ from the exposition text want.
func compare(t *testing.T, registry *metrics.Registry, want string, names ...string) {
	t.Helper()
	if err := testutil.GatherAndCompare(registry.Gatherer(), strings.NewReader(want), names...); err != nil {
		t.Error(err)
	}
}

const errorsHelp = `
# HELP cicd_system_errors_total Failures of a component of the scaler, by component and by the Go type of the error.
# TYPE cicd_system_errors_total counter
`

func TestANonZeroExitOfAContainerIsCountedForItsClass(t *testing.T) {
	r := newRig(t)
	registry := metrics.New(metrics.Config{})
	for _, code := range []string{"0", "127"} {
		runtime := withEnvironment(t, r, podmantest.Exit+"="+code)
		runtime.Metrics = registry
		exited, err := runtime.Run(context.Background(), runRequest(t))
		if err != nil {
			t.Fatal(err)
		}
		awaitClosed(t, exited)
	}
	compare(t, registry, `
# HELP runner_scaler_runner_nonzero_exits_total Runners of the class whose container or VM exited with a code other than 0.
# TYPE runner_scaler_runner_nonzero_exits_total counter
runner_scaler_runner_nonzero_exits_total{runner_class="small"} 1
`, "runner_scaler_runner_nonzero_exits_total")
}

func TestEachFailedRepairStepCountsAPodmanError(t *testing.T) {
	r := newRig(t)
	registry := metrics.New(metrics.Config{})
	r.runtime = withEnvironment(t, r, podmantest.Exit+"=125", podmantest.Stderr+"=storage-0f3a9c71")
	r.runtime.Metrics = registry
	r.runtime.Repair(context.Background(), "small", repairImage)
	compare(t, registry, errorsHelp+`cicd_system_errors_total{cicd_system_component="podman",error_type="*fmt.wrapError"} 2
`, "cicd_system_errors_total")
	for _, failure := range r.logs.Events("repair.step.failed") {
		if got := failure.Attributes["error.type"].String(); got != "*fmt.wrapError" {
			t.Errorf("error.type of the log = %q, want the error_type of the metric", got)
		}
	}
}

func TestAFailedRepairStepIsNotCountedWhenItSucceeds(t *testing.T) {
	r := newRig(t)
	registry := metrics.New(metrics.Config{})
	r.runtime.Metrics = registry
	r.runtime.Repair(context.Background(), "small", repairImage)
	compare(t, registry, "", "cicd_system_errors_total")
}

func TestAFailedListOrStopOfTheMachineCountsAPodmanError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := metrics.New(metrics.Config{})
		r := newMachineRig(t, "running")
		r.machine.Metrics = registry
		r.commands.PSErr = errors.New("ps-boom")
		r.idle(t)
		compare(t, registry, errorsHelp+`cicd_system_errors_total{cicd_system_component="podman",error_type="*errors.errorString"} 1
`, "cicd_system_errors_total")

		r.commands.PSErr = nil
		r.commands.StopErr = errors.New("stop-boom")
		r.run(t, "a")
		r.inner.ExitName("a")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		compare(t, registry, errorsHelp+`cicd_system_errors_total{cicd_system_component="podman",error_type="*errors.errorString"} 2
`, "cicd_system_errors_total")
	})
}
