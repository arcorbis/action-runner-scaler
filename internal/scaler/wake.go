package scaler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// StopForResume stops idle runners while leaving busy runners to finish.
func (s *Scaler) StopForResume(ctx context.Context) error {
	s.scaleMu.Lock()
	defer s.scaleMu.Unlock()
	s.recovering = true
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	var failures []error
	for name, r := range s.counted {
		if r.busy || r.stopping {
			continue
		}
		if err := s.config.Runtime.Stop(ctx, name); err != nil {
			failures = append(failures, fmt.Errorf("stop idle runner %s after wake: %w", name, err))
			continue
		}
		r.stopping = true
		s.logger.Info("runner stopped", s.runnerAttributes(logging.EventRunnerStopped, name, slog.String(logging.AttributeStopReason, logging.StopReasonHostResumed))...)
	}
	return errors.Join(failures...)
}

// EndRecovery allows fresh runners and reconciles the last desired count.
func (s *Scaler) EndRecovery(ctx context.Context) error {
	s.scaleMu.Lock()
	defer s.scaleMu.Unlock()
	s.recovering = false
	return s.reconcile(ctx)
}
