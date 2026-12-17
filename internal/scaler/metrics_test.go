package scaler_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// metricsRig returns a rig of the small class with the given number of places whose scaler records on a registry,
// and the registry, which reads the runners of the class at each scrape.
func metricsRig(t *testing.T, places int) (*rig, *metrics.Registry) {
	t.Helper()
	r := newRig(t, places)
	registry := metrics.New(metrics.Config{Version: "test", Now: func() time.Time { return time.Unix(1765771200, 0) }})
	r.config.Metrics = registry
	var err error
	if r.scaler, err = scaler.New(r.config); err != nil {
		t.Fatal(err)
	}
	registry.AddClass(r.config.Class.Name, r.scaler)
	return r, registry
}

// compare fails the test when the named metrics of the registry differ from the exposition text want.
func compare(t *testing.T, registry *metrics.Registry, want string, names ...string) {
	t.Helper()
	if err := testutil.GatherAndCompare(registry.Gatherer(), strings.NewReader(want), names...); err != nil {
		t.Error(err)
	}
}

const exitsHelp = `
# HELP runner_scaler_runner_exits_total Runners of the class that ended, by reason.
# TYPE runner_scaler_runner_exits_total counter
`

func TestEachPollStampsTheLastMessageOfTheClass(t *testing.T) {
	r, registry := metricsRig(t, 1)
	if err := r.scaler.Scale(context.Background(), scaler.Message{}); err != nil {
		t.Fatal(err)
	}
	compare(t, registry, `
# HELP runner_scaler_listener_last_message_timestamp_seconds Unix time of the last answer to a poll of the listener of the class, in seconds.
# TYPE runner_scaler_listener_last_message_timestamp_seconds gauge
runner_scaler_listener_last_message_timestamp_seconds{runner_class="small"} 1.7657712e+09
`, "runner_scaler_listener_last_message_timestamp_seconds")
}

func TestTheJobsOfAMessageFillTheHistogramsOfTheirClassAndRepository(t *testing.T) {
	r, registry := metricsRig(t, 1)
	started := ciJob
	started.Runner = "mac-mini-small-0123abcd"
	started.Waited = 40 * time.Second
	completed := started
	completed.Result = scaler.ResultFailure
	completed.Ran = 25 * time.Minute
	if err := r.scaler.Scale(context.Background(), scaler.Message{JobsAssigned: []scaler.Job{ciJob}, JobsStarted: []scaler.Job{started}, JobsCompleted: []scaler.Job{completed}}); err != nil {
		t.Fatal(err)
	}
	if got, err := testutil.GatherAndCount(registry.Gatherer(), "runner_scaler_job_queue_duration_seconds", "runner_scaler_job_duration_seconds"); err != nil || got != 2 {
		t.Fatalf("%d job series, %v, want one queue and one duration", got, err)
	}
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
# HELP runner_scaler_job_duration_seconds Time a completed job ran on its runner, in seconds, by result.
# TYPE runner_scaler_job_duration_seconds histogram
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="10"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="30"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="60"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="120"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="300"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="600"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="1200"} 0
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="1800"} 1
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="3600"} 1
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="7200"} 1
runner_scaler_job_duration_seconds_bucket{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget",le="+Inf"} 1
runner_scaler_job_duration_seconds_sum{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget"} 1500
runner_scaler_job_duration_seconds_count{cicd_pipeline_task_run_result="failure",runner_class="small",vcs_repository_name="budget"} 1
`, "runner_scaler_job_queue_duration_seconds", "runner_scaler_job_duration_seconds")
}

func TestTheRunnersOfTheClassAreCountedAvailableAndBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, registry := metricsRig(t, 3)
		r.startRunners(t, 3)
		if err := r.scale(t, started(3, r.runnerName(t, 1))); err != nil {
			t.Fatal(err)
		}
		compare(t, registry, `
# HELP cicd_worker_count Number of runners of the class, by state: available waits for a job, busy runs one.
# TYPE cicd_worker_count gauge
cicd_worker_count{cicd_worker_state="available",runner_class="small"} 2
cicd_worker_count{cicd_worker_state="busy",runner_class="small"} 1
`, "cicd_worker_count")
		r.runtime.Exit(1)
		synctest.Wait()
		compare(t, registry, `
# HELP cicd_worker_count Number of runners of the class, by state: available waits for a job, busy runs one.
# TYPE cicd_worker_count gauge
cicd_worker_count{cicd_worker_state="available",runner_class="small"} 2
cicd_worker_count{cicd_worker_state="busy",runner_class="small"} 0
`, "cicd_worker_count")
	})
}

func TestTheClassIsPausedFromItsThirdEarlyExitUntilThePauseEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, registry := metricsRig(t, 3)
		paused := func(value string) string {
			return `
# HELP runner_scaler_class_paused 1 while the class is paused after repeated early exits, 0 otherwise.
# TYPE runner_scaler_class_paused gauge
runner_scaler_class_paused{runner_class="small"} ` + value + "\n"
		}
		r.startRunners(t, 3)
		r.exit(0, 1)
		compare(t, registry, paused("0"), "runner_scaler_class_paused")
		r.exit(2)
		compare(t, registry, paused("1"), "runner_scaler_class_paused")
		time.Sleep(time.Minute)
		compare(t, registry, paused("0"), "runner_scaler_class_paused")
		compare(t, registry, exitsHelp+`runner_scaler_runner_exits_total{reason="early",runner_class="small"} 3
`, "runner_scaler_runner_exits_total")
	})
}

func TestARunnerThatTookAJobExitsForItsJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, registry := metricsRig(t, 1)
		r.startRunners(t, 1)
		if err := r.scale(t, started(1, r.runnerName(t, 0))); err != nil {
			t.Fatal(err)
		}
		r.exit(0)
		compare(t, registry, exitsHelp+`runner_scaler_runner_exits_total{reason="job",runner_class="small"} 1
`, "runner_scaler_runner_exits_total")
	})
}

func TestAnIdleStoppedRunnerExitsAsIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, registry := metricsRig(t, 1)
		r.startRunners(t, 1)
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		compare(t, registry, "", "runner_scaler_runner_exits_total")
		r.exit(0)
		compare(t, registry, exitsHelp+`runner_scaler_runner_exits_total{reason="idle",runner_class="small"} 1
`, "runner_scaler_runner_exits_total")
	})
}

func TestTheSurplusOfAnAdoptionIsCountedAsSurplus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, registry := metricsRig(t, 1)
		r.runtime.Leftovers = []string{leftoverA, leftoverB, leftoverC}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		compare(t, registry, exitsHelp+`runner_scaler_runner_exits_total{reason="surplus",runner_class="small"} 2
`, "runner_scaler_runner_exits_total")
		r.runtime.ExitAll()
		synctest.Wait()
		compare(t, registry, exitsHelp+`runner_scaler_runner_exits_total{reason="job",runner_class="small"} 1
runner_scaler_runner_exits_total{reason="surplus",runner_class="small"} 2
`, "runner_scaler_runner_exits_total")
	})
}

func TestARunnerEndedByAShutdownExitsAsShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, registry := metricsRig(t, 1)
		ctx, cancel := context.WithCancel(context.Background())
		if err := r.scaler.Scale(ctx, message(1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		cancel()
		r.exit(0)
		compare(t, registry, exitsHelp+`runner_scaler_runner_exits_total{reason="shutdown",runner_class="small"} 1
`, "runner_scaler_runner_exits_total")
	})
}

func TestAFailedRemovalCountsARegistrationError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, registry := metricsRig(t, 1)
		r.registrations.RemoveErr = errors.New("canary refused")
		r.exitedBeforeAJob(t)
		compare(t, registry, `
# HELP cicd_system_errors_total Failures of a component of the scaler, by component and by the Go type of the error.
# TYPE cicd_system_errors_total counter
cicd_system_errors_total{cicd_system_component="registration",error_type="*errors.errorString"} 1
`, "cicd_system_errors_total")
	})
}
