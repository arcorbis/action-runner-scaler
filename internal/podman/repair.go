package podman

import (
	"context"
	"log/slog"
	"strings"
)

// Repair checks and repairs the container storage, then pulls the image. A failure of one step is logged and does not stop the next.
func (r *Runtime) Repair(ctx context.Context, image string) {
	for _, step := range [][]string{{"system", "check", "--repair"}, {"pull", image}} {
		command := "podman " + strings.Join(step, " ")
		if _, err := r.output(ctx, step...); err != nil {
			r.logger().Warn("repair step failed", slog.String("command", command), slog.Any("error", err))
			continue
		}
		r.logger().Info("repair step done", slog.String("command", command))
	}
}
