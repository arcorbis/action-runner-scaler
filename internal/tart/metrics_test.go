package tart_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

var _ tart.Recorder = (*metrics.Registry)(nil)

// compare fails the test when the named metrics of the registry differ from the exposition text want.
func compare(t *testing.T, registry *metrics.Registry, want string, names ...string) {
	t.Helper()
	if err := testutil.GatherAndCompare(registry.Gatherer(), strings.NewReader(want), names...); err != nil {
		t.Error(err)
	}
}

func TestEachNonZeroEndOfASessionIsCountedForTheMacOSClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := metrics.New(metrics.Config{})
		for _, code := range []int{0, 1, -1} {
			r := newRig(t)
			r.runtime.Metrics = registry
			if _, err := r.runtime.Run(context.Background(), request()); err != nil {
				t.Fatal(err)
			}
			r.commands.End(1, code)
			synctest.Wait()
		}
		compare(t, registry, `
# HELP runner_scaler_runner_nonzero_exits_total Runners of the class whose container or VM exited with a code other than 0.
# TYPE runner_scaler_runner_nonzero_exits_total counter
runner_scaler_runner_nonzero_exits_total{runner_class="macos"} 2
`, "runner_scaler_runner_nonzero_exits_total")
	})
}

func TestAFailedRemovalCountsATartError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := metrics.New(metrics.Config{})
		r := newRig(t)
		r.runtime.Metrics = registry
		r.commands.Errs[deletion] = errors.New("invented deletion failure")
		if _, err := r.runtime.Run(context.Background(), request()); err != nil {
			t.Fatal(err)
		}
		r.commands.End(1, 0)
		synctest.Wait()
		compare(t, registry, `
# HELP cicd_system_errors_total Failures of a component of the scaler, by component and by the Go type of the error.
# TYPE cicd_system_errors_total counter
cicd_system_errors_total{cicd_system_component="tart",error_type="*errors.errorString"} 1
`, "cicd_system_errors_total")
	})
}

func TestAFailedRemovalOfAStoppedVMCountsATartError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := metrics.New(metrics.Config{})
		r := newRig(t)
		r.runtime.Metrics = registry
		r.commands.AddStoppedVM(name)
		r.commands.Errs[deletion] = errors.New("invented deletion failure")
		if _, err := r.runtime.Wait(t.Context(), name); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		compare(t, registry, `
# HELP cicd_system_errors_total Failures of a component of the scaler, by component and by the Go type of the error.
# TYPE cicd_system_errors_total counter
cicd_system_errors_total{cicd_system_component="tart",error_type="*errors.errorString"} 1
`, "cicd_system_errors_total")
	})
}
