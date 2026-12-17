package scaler_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// ciJob is the « Tests » job of run 77 of the budget CI workflow, with the ID GitHub gave it.
var ciJob = scaler.Job{Repository: "budget", Workflow: ".github/workflows/ci.yml", Name: "Tests", RunID: 77, ID: "8f2c1b6e-4d3a-4c5b-9e7f-0a1b2c3d4e5f"}

// jobFields are the attributes every job record of ciJob carries on the small class.
var jobFields = map[string]any{
	"runner.class":              "small",
	"vcs.repository.name":       "budget",
	"cicd.pipeline.name":        ".github/workflows/ci.yml",
	"cicd.pipeline.run.id":      int64(77),
	"cicd.pipeline.task.name":   "Tests",
	"cicd.pipeline.task.run.id": "8f2c1b6e-4d3a-4c5b-9e7f-0a1b2c3d4e5f",
}

// with returns the attributes of jobFields and more.
func with(more map[string]any) map[string]any {
	merged := map[string]any{}
	for key, value := range jobFields {
		merged[key] = value
	}
	for key, value := range more {
		merged[key] = value
	}
	return merged
}

func TestAJobThatSucceedsIsLoggedAssignedStartedAndCompletedAtInfo(t *testing.T) {
	r := newRig(t, 1)
	started := ciJob
	started.Runner = "mac-mini-small-0123abcd"
	started.Waited = 40 * time.Second
	completed := started
	completed.Result = scaler.ResultSuccess
	completed.Ran = 5 * time.Minute
	for _, m := range []scaler.Message{{JobsAssigned: []scaler.Job{ciJob}}, {JobsStarted: []scaler.Job{started}}, {JobsCompleted: []scaler.Job{completed}}} {
		if err := r.scaler.Scale(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}

	r.logs.CheckAll(t, testHost)
	assigned := onlyEvent(t, r.logs, "job.assigned")
	checkLevel(t, assigned.Level, slog.LevelInfo)
	checkAttributes(t, assigned, jobFields)
	startedRecord := onlyEvent(t, r.logs, "job.started")
	checkLevel(t, startedRecord.Level, slog.LevelInfo)
	checkAttributes(t, startedRecord, with(map[string]any{"runner.id": "0123abcd", "job.queue.duration": 40.0}))
	completedRecord := onlyEvent(t, r.logs, "job.completed")
	checkLevel(t, completedRecord.Level, slog.LevelInfo)
	checkAttributes(t, completedRecord, with(map[string]any{"runner.id": "0123abcd", "cicd.pipeline.task.run.result": "success", "job.duration": 300.0}))
}

func TestAJobThatFailsIsLoggedCompletedAtWarn(t *testing.T) {
	r := newRig(t, 1)
	failed := ciJob
	failed.Runner = "mac-mini-small-0123abcd"
	failed.Result = scaler.ResultFailure
	if err := r.scaler.Scale(context.Background(), scaler.Message{JobsCompleted: []scaler.Job{failed}}); err != nil {
		t.Fatal(err)
	}

	r.logs.CheckAll(t, testHost)
	completed := onlyEvent(t, r.logs, "job.completed")
	checkLevel(t, completed.Level, slog.LevelWarn)
	checkAttributes(t, completed, with(map[string]any{"cicd.pipeline.task.run.result": "failure"}))
}

func TestAJobCancelledBeforeStartIsLoggedAssignedThenCompletedCancelled(t *testing.T) {
	r := newRig(t, 1)
	cancelled := ciJob
	cancelled.Result = scaler.ResultCancellation
	if err := r.scaler.Scale(context.Background(), scaler.Message{JobsAssigned: []scaler.Job{ciJob}, JobsCompleted: []scaler.Job{cancelled}}); err != nil {
		t.Fatal(err)
	}

	r.logs.CheckAll(t, testHost)
	records := r.logs.Records()
	if len(records) != 2 || records[0].Event != "job.assigned" || records[1].Event != "job.completed" {
		t.Fatalf("records = %v, want job.assigned then job.completed", records)
	}
	checkLevel(t, records[1].Level, slog.LevelWarn)
	checkAttributes(t, records[1], with(map[string]any{"cicd.pipeline.task.run.result": "cancellation"}))
	for _, key := range []string{"runner.id", "job.duration"} {
		if _, ok := records[1].Attributes[key]; ok {
			t.Errorf("job.completed carries %s, want none before a runner took the job", key)
		}
	}
}

// checkLevel reports a level other than want.
func checkLevel(t *testing.T, got, want slog.Level) {
	t.Helper()
	if got != want {
		t.Errorf("level = %s, want %s", got, want)
	}
}
