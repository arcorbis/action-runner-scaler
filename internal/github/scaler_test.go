package github_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

var _ listener.Scaler = github.Messages{}

// recordingScaler records each message it is handed and returns err.
type recordingScaler struct {
	messages []scaler.Message
	err      error
}

func (s *recordingScaler) Scale(_ context.Context, message scaler.Message) error {
	s.messages = append(s.messages, message)
	return s.err
}

func TestTranslateKeepsTheJobsTheStartsAndTheAssignedCount(t *testing.T) {
	message := &scaleset.RunnerScaleSetMessage{
		MessageID:  9,
		Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 4, TotalAvailableJobs: 2},
		JobAvailableMessages: []*scaleset.JobAvailable{
			{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 11}},
			nil,
			{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 12}},
		},
		JobStartedMessages: []*scaleset.JobStarted{{RunnerName: "mac-mini-small-aaaaaaaa"}, nil},
	}
	got := github.Translate(message)
	if !slices.Equal(got.Available, []int64{11, 12}) {
		t.Errorf("Available = %v, want [11 12]", got.Available)
	}
	if len(got.JobsStarted) != 1 || got.JobsStarted[0].Runner != "mac-mini-small-aaaaaaaa" {
		t.Errorf("JobsStarted = %+v, want one on mac-mini-small-aaaaaaaa", got.JobsStarted)
	}
	if got.Assigned == nil || *got.Assigned != 4 {
		t.Errorf("Assigned = %v, want 4", got.Assigned)
	}
}

// queued is the queue time of every job message of the translation tests.
var queued = time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

// jobBase returns the base of a job message of the budget CI workflow, run 77, job « Tests » and its ID.
func jobBase() scaleset.JobMessageBase {
	return scaleset.JobMessageBase{
		RepositoryName:     "budget",
		OwnerName:          "arcorbis",
		JobWorkflowRef:     "arcorbis/budget/.github/workflows/ci.yml@refs/pull/9/merge",
		JobDisplayName:     "Tests",
		WorkflowRunID:      77,
		JobID:              "8f2c1b6e-4d3a-4c5b-9e7f-0a1b2c3d4e5f",
		QueueTime:          queued,
		ScaleSetAssignTime: queued.Add(2 * time.Second),
		RunnerAssignTime:   queued.Add(40 * time.Second),
		FinishTime:         queued.Add(5*time.Minute + 40*time.Second),
	}
}

func TestTranslateDescribesEachJobAssignedStartedAndCompleted(t *testing.T) {
	message := &scaleset.RunnerScaleSetMessage{
		JobAssignedMessages:  []*scaleset.JobAssigned{{JobMessageBase: jobBase()}, nil},
		JobStartedMessages:   []*scaleset.JobStarted{{RunnerName: "mac-small-aaaaaaaa", JobMessageBase: jobBase()}},
		JobCompletedMessages: []*scaleset.JobCompleted{{RunnerName: "mac-small-aaaaaaaa", Result: "Failed", JobMessageBase: jobBase()}, nil},
	}
	got := github.Translate(message)
	job := scaler.Job{Repository: "budget", Workflow: ".github/workflows/ci.yml", Name: "Tests", RunID: 77, ID: "8f2c1b6e-4d3a-4c5b-9e7f-0a1b2c3d4e5f"}
	if !slices.Equal(got.JobsAssigned, []scaler.Job{job}) {
		t.Errorf("JobsAssigned = %+v, want %+v", got.JobsAssigned, job)
	}
	started := job
	started.Runner = "mac-small-aaaaaaaa"
	started.Waited = 40 * time.Second
	if !slices.Equal(got.JobsStarted, []scaler.Job{started}) {
		t.Errorf("JobsStarted = %+v, want %+v", got.JobsStarted, started)
	}
	completed := job
	completed.Runner = "mac-small-aaaaaaaa"
	completed.Result = scaler.ResultFailure
	completed.Ran = 5 * time.Minute
	if !slices.Equal(got.JobsCompleted, []scaler.Job{completed}) {
		t.Errorf("JobsCompleted = %+v, want %+v", got.JobsCompleted, completed)
	}
}

func TestTranslateGivesEachResultItsPipelineResult(t *testing.T) {
	for reported, want := range map[string]string{
		"Succeeded": scaler.ResultSuccess,
		"succeeded": scaler.ResultSuccess,
		"Failed":    scaler.ResultFailure,
		"Canceled":  scaler.ResultCancellation,
		"cancelled": scaler.ResultCancellation,
		"Abandoned": "abandoned",
	} {
		message := &scaleset.RunnerScaleSetMessage{JobCompletedMessages: []*scaleset.JobCompleted{{Result: reported, JobMessageBase: jobBase()}}}
		if got := github.Translate(message).JobsCompleted[0].Result; got != want {
			t.Errorf("result of %q = %q, want %q", reported, got, want)
		}
	}
}

func TestTranslateOfAJobCancelledBeforeAnyRunnerHasNoRunnerAndNoRunTime(t *testing.T) {
	base := jobBase()
	base.RunnerAssignTime = time.Time{}
	message := &scaleset.RunnerScaleSetMessage{JobCompletedMessages: []*scaleset.JobCompleted{{Result: "Canceled", JobMessageBase: base}}}
	got := github.Translate(message).JobsCompleted[0]
	if got.Runner != "" || got.Ran != 0 || got.Result != scaler.ResultCancellation {
		t.Errorf("completed = %+v, want no runner, no run time and a cancellation", got)
	}
}

func TestTranslateKeepsAWorkflowReferenceOfAnotherRepositoryWhole(t *testing.T) {
	base := jobBase()
	base.JobWorkflowRef = "arcorbis/actions/.github/workflows/semgrep.yml@refs/tags/semgrep-v1.0.0"
	message := &scaleset.RunnerScaleSetMessage{JobAssignedMessages: []*scaleset.JobAssigned{{JobMessageBase: base}}}
	if got := github.Translate(message).JobsAssigned[0].Workflow; got != base.JobWorkflowRef {
		t.Errorf("Workflow = %q, want the whole reference %q", got, base.JobWorkflowRef)
	}
}

func TestTranslateReportsNothingForAMessageWithoutContent(t *testing.T) {
	for _, message := range []*scaleset.RunnerScaleSetMessage{nil, {MessageID: 3}} {
		if got := github.Translate(message); !reflect.DeepEqual(got, scaler.Message{}) {
			t.Errorf("Translate(%v) = %+v, want the zero message", message, got)
		}
	}
}

func TestMessagesHandsTheTranslatedMessageToTheScaler(t *testing.T) {
	core := &recordingScaler{err: errors.New("scale refused")}
	message := &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 2}}
	err := github.Messages{Scaler: core}.Scale(context.Background(), message)
	if !errors.Is(err, core.err) {
		t.Fatalf("Scale error = %v, want the scaler's", err)
	}
	if len(core.messages) != 1 || !reflect.DeepEqual(core.messages[0], github.Translate(message)) {
		t.Fatalf("messages = %+v, want the translation of the one message", core.messages)
	}
}
