package scaler_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

func (r *rig) send(t *testing.T, message scaler.Message) {
	t.Helper()
	if err := r.scaler.Scale(context.Background(), message); err != nil {
		t.Fatal(err)
	}
}

func TestARunnerKnowsItsJobFromTheStartToTheExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		two := 2
		r.send(t, scaler.Message{Assigned: &two})
		requests := r.runtime.Requests()
		if len(requests) != 2 {
			t.Fatalf("%d runners, want 2", len(requests))
		}
		took, other := requests[0], requests[1]
		if got := took.Job(); len(got) != 0 {
			t.Fatalf("job %v before one started", got)
		}
		started := ciJob
		started.Runner = took.Name
		r.send(t, scaler.Message{JobsStarted: []scaler.Job{started}})
		got := map[string]any{}
		for _, attribute := range took.Job() {
			got[attribute.Key] = attribute.Value.Any()
		}
		want := map[string]any{
			"vcs.repository.name": "budget", "cicd.pipeline.name": ".github/workflows/ci.yml", "cicd.pipeline.run.id": int64(77),
			"cicd.pipeline.task.name": "Tests", "cicd.pipeline.task.run.id": ciJob.ID,
		}
		for key, value := range want {
			if got[key] != value {
				t.Errorf("%s = %v, want %v", key, got[key], value)
			}
		}
		if len(got) != len(want) {
			t.Errorf("attributes %v, want %v", got, want)
		}
		if got := other.Job(); len(got) != 0 {
			t.Errorf("the other runner has the job %v", got)
		}
		r.runtime.ExitName(took.Name)
		synctest.Wait()
		if got := took.Job(); len(got) != 0 {
			t.Errorf("job %v after the exit", got)
		}
		// The message of a short job can come after the exit of its runner.
		r.send(t, scaler.Message{JobsStarted: []scaler.Job{started}})
		if got := took.Job(); len(got) != 0 {
			t.Errorf("job %v kept for a runner that exited", got)
		}
	})
}

func TestTheWaitCountsFromTheAssignmentWhenGitHubDoesNotSayIt(t *testing.T) {
	for name, test := range map[string]struct {
		said time.Duration
		want any
	}{
		"not said": {0, 40.0},
		"said":     {90 * time.Second, 90.0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, 1)
				r.send(t, scaler.Message{JobsAssigned: []scaler.Job{ciJob}})
				time.Sleep(40 * time.Second)
				started := ciJob
				started.Runner, started.Waited = "mac-mini-small-0123abcd", test.said
				r.send(t, scaler.Message{JobsStarted: []scaler.Job{started}})
				checkAttributes(t, onlyEvent(t, r.logs, "job.started"), with(map[string]any{"runner.id": "0123abcd", "job.queue.duration": test.want}))
			})
		})
	}
}

func TestAJobThatEndedOrStartedIsNoLongerWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		cancelled := ciJob
		cancelled.Result = scaler.ResultCancellation
		r.send(t, scaler.Message{JobsAssigned: []scaler.Job{ciJob}})
		r.send(t, scaler.Message{JobsCompleted: []scaler.Job{cancelled}})
		time.Sleep(time.Minute)
		started := ciJob
		started.Runner = "mac-mini-small-0123abcd"
		r.send(t, scaler.Message{JobsStarted: []scaler.Job{started}})
		if waited, ok := onlyEvent(t, r.logs, "job.started").Attributes["job.queue.duration"]; ok {
			t.Errorf("job.queue.duration = %v for a job that ended before, want none", waited)
		}
	})
}
