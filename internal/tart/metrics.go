package tart

import "github.com/arcorbis/action-runner-scaler/internal/runner"

// Recorder counts what tart reports. *metrics.Registry satisfies it.
type Recorder interface {
	// NonZeroExit counts a runner of the class whose SSH session in its VM ended with a code other than 0.
	NonZeroExit(class runner.ClassName)
	// TartError counts a failure of tart.
	TartError(err error)
}

// noRecorder counts nothing.
type noRecorder struct{}

func (noRecorder) NonZeroExit(runner.ClassName) {}
func (noRecorder) TartError(error)              {}

func (r *Runtime) metrics() Recorder {
	if r.Metrics == nil {
		return noRecorder{}
	}
	return r.Metrics
}
