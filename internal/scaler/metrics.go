package scaler

import (
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Metrics counts what a scaler sees. *metrics.Registry satisfies it.
type Metrics interface {
	// Polled marks the answer to one poll of the listener of the class.
	Polled(class runner.ClassName)
	// JobStarted observes how long a job waited from its queueing to its runner.
	JobStarted(class runner.ClassName, repository string, waited time.Duration)
	// JobCompleted observes how long a completed job ran on its runner, by result.
	JobCompleted(class runner.ClassName, repository, result string, ran time.Duration)
	// RunnerExited counts a runner of the class that ended, by reason.
	RunnerExited(class runner.ClassName, reason string)
	// RegistrationError counts a failure of a runner registration with GitHub.
	RegistrationError(err error)
}

// The reasons a runner ends, as RunnerExited counts them.
const (
	// ExitJob is the exit of a runner that took a job, or of an adopted one.
	ExitJob = "job"
	// ExitIdle is the exit of a runner that the scaler stopped after it waited too long for a job.
	ExitIdle = "idle"
	// ExitSurplus is the stop of a runner of a previous run beyond the places of its class.
	ExitSurplus = "surplus"
	// ExitEarly is the exit of a runner that took no job and that the scaler did not stop.
	ExitEarly = "early"
	// ExitShutdown is the exit of a runner that took no job once the scaler was cancelled.
	ExitShutdown = "shutdown"
)

// noMetrics counts nothing.
type noMetrics struct{}

func (noMetrics) Polled(runner.ClassName)                                      {}
func (noMetrics) JobStarted(runner.ClassName, string, time.Duration)           {}
func (noMetrics) JobCompleted(runner.ClassName, string, string, time.Duration) {}
func (noMetrics) RunnerExited(runner.ClassName, string)                        {}
func (noMetrics) RegistrationError(error)                                      {}

// exitReason returns the reason a runner ended: its job when it took one, then the idle stop, then the end of the
// scaler, and an early exit otherwise.
func exitReason(busy, stopping, cancelled bool) string {
	switch {
	case busy:
		return ExitJob
	case stopping:
		return ExitIdle
	case cancelled:
		return ExitShutdown
	default:
		return ExitEarly
	}
}
