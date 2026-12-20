package scaler

import (
	"context"
	"log/slog"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// RetireIdle retires locally idle runners once job acquisition has stopped.
// GitHub guards against assignments that arrived after the last poll.
func (s *Scaler) RetireIdle(ctx context.Context) {
	s.countedMu.Lock()
	var idle []string
	for name, entry := range s.counted {
		if !entry.busy && !entry.stopping {
			idle = append(idle, name)
		}
	}
	s.countedMu.Unlock()
	for _, name := range idle {
		if ctx.Err() != nil {
			return
		}
		s.retire(ctx, name, "handover")
	}
}

// retire stops a managed runner only once its registration can no longer accept a job.
func (s *Scaler) retire(ctx context.Context, name, reason string) bool {
	if name == s.config.Image || !runner.IsName(s.config.Host, s.config.Class.Name, name) || !s.remove(ctx, name) {
		return false
	}
	if err := s.config.Runtime.Stop(ctx, name); err != nil {
		s.logger.Error("runner stop failed", s.runnerAttributes(logging.EventRunnerStopFailed, name, logging.Error(err))...)
		return false
	}
	s.logger.Info("runner stopped", s.runnerAttributes(logging.EventRunnerStopped, name, slog.String(logging.AttributeStopReason, reason))...)
	return true
}
