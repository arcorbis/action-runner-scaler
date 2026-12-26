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
	// Waited is how long a started job waited from its queueing to its runner. Zero when GitHub does not say it: the
	// scaler then counts from the assignment.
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
		s.assigned[job.ID] = s.now()
		s.logger.Info("job assigned", s.jobAttributes(logging.EventJobAssigned, job)...)
	}
	for _, job := range message.JobsStarted {
		s.keepJob(job)
		if at, ok := s.assigned[job.ID]; ok && job.Waited == 0 {
			job.Waited = s.now().Sub(at)
		}
		delete(s.assigned, job.ID)
		attributes := s.jobAttributes(logging.EventJobStarted, job, slog.String(logging.AttributeRunnerID, runner.ID(job.Runner)))
		if job.Waited > 0 {
			attributes = append(attributes, logging.Seconds(logging.AttributeJobQueueDuration, job.Waited))
		}
		s.logger.Info("job started", attributes...)
		s.metrics.JobStarted(class, job.Repository, job.Waited)
	}
	for _, job := range message.JobsCompleted {
		// A job can be cancelled before a runner takes it.
		delete(s.assigned, job.ID)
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
	attributes := []any{logging.Event(event), slog.String(logging.AttributeClass, string(s.config.Class.Name))}
	for _, attribute := range job.attributes() {
		attributes = append(attributes, attribute)
	}
	return append(attributes, more...)
}

// attributes returns the repository, the workflow, the run, the name and the ID of the job.
func (j Job) attributes() []slog.Attr {
	return []slog.Attr{
		slog.String(logging.AttributeRepository, j.Repository),
		slog.String(logging.AttributeWorkflow, j.Workflow),
		slog.Int64(logging.AttributeWorkflowRunID, j.RunID),
		slog.String(logging.AttributeJobName, j.Name),
		slog.String(logging.AttributeJobID, j.ID),
	}
}

// keepJob remembers the job of a runner until its exit. A runner that already exited is not remembered.
func (s *Scaler) keepJob(job Job) {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	if entry, ok := s.counted[job.Runner]; ok {
		entry.job = &job
	}
}

// takenJob returns the attributes of the job that the runner took, or none.
func (s *Scaler) takenJob(name string) []slog.Attr {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	entry, ok := s.counted[name]
	if !ok || entry.job == nil {
		return nil
	}
	return entry.job.attributes()
}
