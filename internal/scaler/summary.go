package scaler

import (
	"context"
	"log/slog"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Machine reads the load of the machine that runs the runners of a class.
type Machine interface {
	// Load returns the load of the machine. It reports false, without an error, when the machine does not run.
	Load(ctx context.Context) (runner.Load, bool, error)
}

// period counts what the scale set reported since the last summary.
type period struct {
	polls     int
	assigned  int
	started   int
	completed int
}

// count adds one poll and the jobs of its message to the period.
func (s *Scaler) count(message Message) {
	s.periodMu.Lock()
	defer s.periodMu.Unlock()
	s.period.polls++
	s.period.assigned += len(message.JobsAssigned)
	s.period.started += len(message.JobsStarted)
	s.period.completed += len(message.JobsCompleted)
}

// Summarize writes a summary of the class every SummaryInterval until ctx ends.
// A panic is written as scaler.panicked and exits the process.
func (s *Scaler) Summarize(ctx context.Context) {
	defer logging.Recover(s.logger)
	ticker := time.NewTicker(SummaryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.summarize(ctx)
		}
	}
}

// summarize writes one summary: the runners idle and busy, the polls and jobs of the period, and the load of the
// machine when it runs. It then starts a new period.
func (s *Scaler) summarize(ctx context.Context) {
	s.periodMu.Lock()
	counts := s.period
	s.period = period{}
	s.periodMu.Unlock()
	idle, busy := s.runners()
	attributes := []any{
		logging.Event(logging.EventScaleSetSummary),
		slog.String(logging.AttributeClass, string(s.config.Class.Name)),
		slog.Int(logging.AttributeRunnersIdle, idle),
		slog.Int(logging.AttributeRunnersBusy, busy),
		slog.Int(logging.AttributePolls, counts.polls),
		slog.Int(logging.AttributeJobsAssigned, counts.assigned),
		slog.Int(logging.AttributeJobsStarted, counts.started),
		slog.Int(logging.AttributeJobsCompleted, counts.completed),
	}
	if s.config.Machine != nil {
		load, running, err := s.config.Machine.Load(ctx)
		switch {
		case err != nil:
			s.logger.Warn("machine load not read", logging.Event(logging.EventMachineLoadFailed),
				slog.String(logging.AttributeClass, string(s.config.Class.Name)), logging.Error(err))
		case running:
			attributes = append(attributes,
				slog.Float64(logging.AttributeLoadAverage, load.Average),
				slog.Int(logging.AttributeAvailableMemory, load.AvailableMiB))
		}
	}
	s.logger.Info("scale set summary", attributes...)
}

// runners returns the number of counted runners waiting for a job and the number running one.
func (s *Scaler) runners() (idle, busy int) {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	for _, r := range s.counted {
		if r.busy {
			busy++
		} else {
			idle++
		}
	}
	return idle, busy
}
