package podman

import (
	"context"
	"log/slog"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// repairStep is one command of the repair and its name in a log line.
type repairStep struct {
	name      string
	arguments []string
}

// Repair checks and repairs the container storage, then pulls the image. A failure of one step is logged and counted,
// and does not stop the next.
func (r *Runtime) Repair(ctx context.Context, class runner.ClassName, image string) {
	steps := []repairStep{
		{logging.RepairStepSystemCheck, []string{"system", "check", "--repair"}},
		{logging.RepairStepPull, []string{"pull", image}},
	}
	for _, step := range steps {
		attributes := []any{slog.String(logging.AttributeClass, string(class)), slog.String(logging.AttributeRepairStep, step.name)}
		if _, err := r.output(ctx, step.arguments...); err != nil {
			r.logger().Error("repair step failed", append(attributes, logging.Event(logging.EventRepairStepFailed), logging.Error(err))...)
			recorderOr(r.Metrics).PodmanError(err)
			continue
		}
		r.logger().Info("repair step done", append(attributes, logging.Event(logging.EventRepairStepDone))...)
	}
}
