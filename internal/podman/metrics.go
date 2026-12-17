package podman

import "github.com/arcorbis/action-runner-scaler/internal/runner"

// Recorder counts what podman reports. *metrics.Registry satisfies it.
type Recorder interface {
	// NonZeroExit counts a runner of the class whose container exited with a code other than 0.
	NonZeroExit(class runner.ClassName)
	// PodmanError counts a failure of podman or of its machine.
	PodmanError(err error)
}

// noRecorder counts nothing.
type noRecorder struct{}

func (noRecorder) NonZeroExit(runner.ClassName) {}
func (noRecorder) PodmanError(error)            {}

// recorderOr returns recorder, or a recorder that counts nothing when it is nil.
func recorderOr(recorder Recorder) Recorder {
	if recorder == nil {
		return noRecorder{}
	}
	return recorder
}
