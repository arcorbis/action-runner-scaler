package github

import (
	"context"
	"strings"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// Scaler is the core that a listener drives. *scaler.Scaler satisfies it.
type Scaler interface {
	Scale(ctx context.Context, message scaler.Message) error
}

// Messages hands each message of a listener to a scaler, as a scaler.Message.
type Messages struct {
	Scaler Scaler
}

var _ listener.Scaler = Messages{}

// Scale translates the message and hands it to the scaler.
func (m Messages) Scale(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	return m.Scaler.Scale(ctx, Translate(message))
}

// Translate returns the scaler.Message of a listener message. A nil message, and a nil job inside one, report nothing.
func Translate(message *scaleset.RunnerScaleSetMessage) scaler.Message {
	var translated scaler.Message
	if message == nil {
		return translated
	}
	for _, job := range message.JobAvailableMessages {
		if job != nil {
			translated.Available = append(translated.Available, job.RunnerRequestID)
		}
	}
	for _, job := range message.JobAssignedMessages {
		if job != nil {
			translated.JobsAssigned = append(translated.JobsAssigned, describe(job.JobMessageBase))
		}
	}
	for _, job := range message.JobStartedMessages {
		if job != nil {
			started := describe(job.JobMessageBase)
			started.Runner = job.RunnerName
			started.Waited = between(job.QueueTime, job.RunnerAssignTime)
			translated.JobsStarted = append(translated.JobsStarted, started)
		}
	}
	for _, job := range message.JobCompletedMessages {
		if job != nil {
			completed := describe(job.JobMessageBase)
			completed.Runner = job.RunnerName
			completed.Result = result(job.Result)
			completed.Ran = between(job.RunnerAssignTime, job.FinishTime)
			translated.JobsCompleted = append(translated.JobsCompleted, completed)
		}
	}
	if message.Statistics != nil {
		assigned := message.Statistics.TotalAssignedJobs
		translated.Assigned = &assigned
	}
	return translated
}

// describe returns the repository, workflow, run, name and ID of a job message.
func describe(job scaleset.JobMessageBase) scaler.Job {
	return scaler.Job{
		Repository: job.RepositoryName,
		Workflow:   workflowPath(job.JobWorkflowRef, job.OwnerName, job.RepositoryName),
		Name:       job.JobDisplayName,
		RunID:      job.WorkflowRunID,
		ID:         job.JobID,
	}
}

// workflowPath returns the path of the workflow file of a reference of the form owner/repository/path@ref.
// A reference of another form is returned whole.
func workflowPath(reference, owner, repository string) string {
	path, _, _ := strings.Cut(reference, "@")
	if trimmed, ok := strings.CutPrefix(path, owner+"/"+repository+"/"); ok {
		return trimmed
	}
	return reference
}

// between returns the time from start to end, or zero when either is unknown or end comes first.
func between(start, end time.Time) time.Duration {
	if start.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start)
}

// result returns the cicd.pipeline.result of a job result GitHub reports. An unknown result is returned in lower case.
func result(reported string) string {
	switch lower := strings.ToLower(reported); lower {
	case "succeeded", "success":
		return scaler.ResultSuccess
	case "failed", "failure":
		return scaler.ResultFailure
	case "canceled", "cancelled":
		return scaler.ResultCancellation
	default:
		return lower
	}
}
