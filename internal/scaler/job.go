package scaler

import (
	"context"
	"log/slog"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Job is a job of the scale set, as one of its messages describes it.
type Job struct {
	// Repository is the name of the repository, without its owner.
	Repository string
	// Workflow is the path of the workflow file in its repository.
	Workflow string
	// Name is the display name of the job.
	Name string
	// RunID is the ID of the workflow run.
	RunID int64
	// ID is the ID of the job, a task run in the OpenTelemetry conventions.
	ID string
	// Runner is the name of the runner that took the job, or empty before one did.
	Runner string
	// Result is the result of a completed job, a value of cicd.pipeline.task.run.result, or empty before the job completed.
	Result string
	// Waited is how long a started job waited from its queueing to its runner. Zero when unknown.
	Waited time.Duration
	// Ran is how long a completed job ran on its runner. Zero when unknown.
	Ran time.Duration
}

// The values of cicd.pipeline.task.run.result that GitHub reports.
const (
	ResultSuccess      = "success"
	ResultFailure      = "failure"
	ResultCancellation = "cancellation"
)

// reportJobs writes one record per job assigned, started and completed, in that order, and observes the queue
// time of each started job and the duration of each completed one.
func (s *Scaler) reportJobs(message Message) {
	class := s.config.Class.Name
	for _, job := range message.JobsAssigned {
		s.logger.Info("job assigned", s.jobAttributes(logging.EventJobAssigned, job)...)
	}
	for _, job := range message.JobsStarted {
		attributes := s.jobAttributes(logging.EventJobStarted, job, slog.String(logging.AttributeRunnerID, runner.ID(job.Runner)))
		if job.Waited > 0 {
			attributes = append(attributes, logging.Seconds(logging.AttributeJobQueueDuration, job.Waited))
		}
		s.logger.Info("job started", attributes...)
		s.metrics.JobStarted(class, job.Repository, job.Waited)
	}
	for _, job := range message.JobsCompleted {
		attributes := s.jobAttributes(logging.EventJobCompleted, job, slog.String(logging.AttributeJobResult, job.Result))
		if job.Runner != "" {
			attributes = append(attributes, slog.String(logging.AttributeRunnerID, runner.ID(job.Runner)))
		}
		if job.Ran > 0 {
			attributes = append(attributes, logging.Seconds(logging.AttributeJobDuration, job.Ran))
		}
		level := slog.LevelInfo
		if job.Result != ResultSuccess {
			level = slog.LevelWarn
		}
		s.logger.Log(context.Background(), level, "job completed", attributes...)
		s.metrics.JobCompleted(class, job.Repository, job.Result, job.Ran)
	}
}

// jobAttributes returns the event, the class and the job's repository, workflow, run, name and ID, followed by more.
func (s *Scaler) jobAttributes(event string, job Job, more ...any) []any {
	return append([]any{
		logging.Event(event),
		slog.String(logging.AttributeClass, string(s.config.Class.Name)),
		slog.String(logging.AttributeRepository, job.Repository),
		slog.String(logging.AttributeWorkflow, job.Workflow),
		slog.Int64(logging.AttributeWorkflowRunID, job.RunID),
		slog.String(logging.AttributeJobName, job.Name),
		slog.String(logging.AttributeJobID, job.ID),
	}, more...)
}
