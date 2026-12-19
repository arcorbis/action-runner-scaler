package metrics_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// newRegistry returns a registry of version v1.2.3 whose clock stands still.
func newRegistry(t *testing.T) *metrics.Registry {
	t.Helper()
	return metrics.New(metrics.Config{
		Version: "v1.2.3",
		Now:     func() time.Time { return time.Unix(1765771200, 500_000_000) },
	})
}

// compare fails the test when the named metrics of the registry differ from the exposition text want.
func compare(t *testing.T, registry *metrics.Registry, want string, names ...string) {
	t.Helper()
	if err := testutil.GatherAndCompare(registry.Gatherer(), strings.NewReader(want), names...); err != nil {
		t.Error(err)
	}
}

func TestTheBuildInfoCarriesTheVersion(t *testing.T) {
	registry := newRegistry(t)
	compare(t, registry, `
# HELP runner_scaler_build_info Always 1, with the version of the scaler as a label.
# TYPE runner_scaler_build_info gauge
runner_scaler_build_info{version="v1.2.3"} 1
`, "runner_scaler_build_info")
}

func TestContainerResourcesExposeBoundedPrometheusSeries(t *testing.T) {
	registry := newRegistry(t)
	registry.ContainerResources("medium", runner.ContainerResources{})
	registry.ContainerResources("medium", runner.ContainerResources{Samples: 1, MemoryPeakBytes: 1024, OOMKills: 2})
	registry.ContainerResources("medium", runner.ContainerResources{Samples: 2, MemoryPeakBytes: 2048, CPUMeanCores: 1.5})
	families, err := registry.Gatherer().Gather()
	if err != nil {
		t.Fatal(err)
	}
	const memory = "runner_scaler_container_memory_peak_bytes"
	const cpu = "runner_scaler_container_cpu_mean_cores"
	const oom = "runner_scaler_container_oom_kills_total"
	want := map[string]float64{memory: 3072, cpu: 1.5, oom: 2}
	for _, family := range families {
		sum, exists := want[family.GetName()]
		if !exists {
			continue
		}
		series := family.GetMetric()
		if len(series) != 1 || len(series[0].GetLabel()) != 1 ||
			series[0].GetLabel()[0].GetName() != "runner_class" || series[0].GetLabel()[0].GetValue() != "medium" {
			t.Fatalf("unexpected series for %s: %v", family.GetName(), series)
		}
		metric := series[0]
		got := metric.GetCounter().GetValue()
		if histogram := metric.GetHistogram(); histogram != nil {
			got = histogram.GetSampleSum()
			count := uint64(1)
			if family.GetName() == memory {
				count = 2
			}
			if histogram.GetSampleCount() != count {
				t.Errorf("count for %s = %d, want %d", family.GetName(), histogram.GetSampleCount(), count)
			}
		}
		if got != sum {
			t.Errorf("sum for %s = %f, want %f", family.GetName(), got, sum)
		}
		delete(want, family.GetName())
	}
	if len(want) > 0 {
		t.Errorf("missing metric families: %v", want)
	}
}

func TestTheMaximumOfEachClassIsAGauge(t *testing.T) {
	registry := newRegistry(t)
	registry.SetMaxRunners("small", 4)
	registry.SetMaxRunners("macos", 2)
	compare(t, registry, `
# HELP runner_scaler_max_runners Largest number of runners of the class at once.
# TYPE runner_scaler_max_runners gauge
runner_scaler_max_runners{runner_class="macos"} 2
runner_scaler_max_runners{runner_class="small"} 4
`, "runner_scaler_max_runners")
}

func TestAStartedJobFillsTheQueueHistogram(t *testing.T) {
	registry := newRegistry(t)
	registry.JobStarted("small", "budget", 40*time.Second)
	registry.JobStarted("small", "budget", 0)
	compare(t, registry, `
# HELP runner_scaler_job_queue_duration_seconds Time from the queueing of a job to its runner, in seconds.
# TYPE runner_scaler_job_queue_duration_seconds histogram
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="1"} 0
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="5"} 0
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="15"} 0
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="30"} 0
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="60"} 1
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="120"} 1
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="300"} 1
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="600"} 1
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="1800"} 1
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="3600"} 1
runner_scaler_job_queue_duration_seconds_bucket{runner_class="small",vcs_repository_name="budget",le="+Inf"} 1
runner_scaler_job_queue_duration_seconds_sum{runner_class="small",vcs_repository_name="budget"} 40
runner_scaler_job_queue_duration_seconds_count{runner_class="small",vcs_repository_name="budget"} 1
`, "runner_scaler_job_queue_duration_seconds")
}

func TestACompletedJobFillsTheDurationHistogramOfItsResult(t *testing.T) {
	registry := newRegistry(t)
	registry.JobCompleted("medium", "actions", "failure", 25*time.Minute)
	registry.JobCompleted("medium", "actions", "cancellation", 0)
	compare(t, registry, `
# HELP runner_scaler_job_duration_seconds Time a completed job ran on its runner, in seconds, by result.
# TYPE runner_scaler_job_duration_seconds histogram
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="10"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="30"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="60"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="120"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="300"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="600"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="1200"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="1800"} 1
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="3600"} 1
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="7200"} 1
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions",le="+Inf"} 1
runner_scaler_job_duration_seconds_sum{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions"} 1500
runner_scaler_job_duration_seconds_count{cicd_pipeline_task_run_result="failure",runner_class="medium",vcs_repository_name="actions"} 1
`, "runner_scaler_job_duration_seconds")
}

func TestEachExitIsCountedByClassAndReason(t *testing.T) {
	registry := newRegistry(t)
	for _, reason := range []string{"job", "job", "idle", "surplus", "early", "shutdown"} {
		registry.RunnerExited("small", reason)
	}
	registry.RunnerExited("macos", "job")
	compare(t, registry, `
# HELP runner_scaler_runner_exits_total Runners of the class that ended, by reason.
# TYPE runner_scaler_runner_exits_total counter
runner_scaler_runner_exits_total{reason="early",runner_class="small"} 1
runner_scaler_runner_exits_total{reason="idle",runner_class="small"} 1
runner_scaler_runner_exits_total{reason="job",runner_class="macos"} 1
runner_scaler_runner_exits_total{reason="job",runner_class="small"} 2
runner_scaler_runner_exits_total{reason="shutdown",runner_class="small"} 1
runner_scaler_runner_exits_total{reason="surplus",runner_class="small"} 1
`, "runner_scaler_runner_exits_total")
}

func TestEachNonZeroExitIsCountedByClass(t *testing.T) {
	registry := newRegistry(t)
	registry.NonZeroExit("large")
	registry.NonZeroExit("large")
	registry.NonZeroExit("macos")
	compare(t, registry, `
# HELP runner_scaler_runner_nonzero_exits_total Runners of the class whose container or VM exited with a code other than 0.
# TYPE runner_scaler_runner_nonzero_exits_total counter
runner_scaler_runner_nonzero_exits_total{runner_class="large"} 2
runner_scaler_runner_nonzero_exits_total{runner_class="macos"} 1
`, "runner_scaler_runner_nonzero_exits_total")
}

func TestEachComponentCountsItsErrorsByTheirLogType(t *testing.T) {
	registry := newRegistry(t)
	wrapped := fmt.Errorf("close: %w", errors.New("canary-host refused"))
	registry.ListenerError(wrapped)
	registry.RegistrationError(errors.New("canary-runner-name"))
	registry.PodmanError(wrapped)
	registry.PodmanError(wrapped)
	registry.TartError(errors.Join(wrapped))
	if logging.ErrorType(wrapped) != "*fmt.wrapError" {
		t.Fatalf("the error.type of the log is %q, want *fmt.wrapError", logging.ErrorType(wrapped))
	}
	compare(t, registry, `
# HELP cicd_system_errors_total Failures of a component of the scaler, by component and by the Go type of the error.
# TYPE cicd_system_errors_total counter
cicd_system_errors_total{cicd_system_component="listener",error_type="*fmt.wrapError"} 1
cicd_system_errors_total{cicd_system_component="podman",error_type="*fmt.wrapError"} 2
cicd_system_errors_total{cicd_system_component="registration",error_type="*errors.errorString"} 1
cicd_system_errors_total{cicd_system_component="tart",error_type="*errors.joinError"} 1
`, "cicd_system_errors_total")
}

func TestAPollStampsTheTimeOfTheLastMessageOfItsClass(t *testing.T) {
	registry := newRegistry(t)
	registry.Polled("small")
	compare(t, registry, `
# HELP runner_scaler_listener_last_message_timestamp_seconds Unix time of the last answer to a poll of the listener of the class, in seconds.
# TYPE runner_scaler_listener_last_message_timestamp_seconds gauge
runner_scaler_listener_last_message_timestamp_seconds{runner_class="small"} 1.7657712005e+09
`, "runner_scaler_listener_last_message_timestamp_seconds")
}

func TestANilRegistryRecordsNothing(t *testing.T) {
	var registry *metrics.Registry
	registry.SetMaxRunners("small", 1)
	registry.Polled("small")
	registry.JobStarted("small", "budget", time.Second)
	registry.JobCompleted("small", "budget", "success", time.Second)
	registry.RunnerExited("small", "job")
	registry.NonZeroExit("small")
	registry.ListenerError(errors.New("x"))
	registry.RegistrationError(errors.New("x"))
	registry.PodmanError(errors.New("x"))
	registry.TartError(errors.New("x"))
	registry.AddClass("small", &fakeClass{})
}
