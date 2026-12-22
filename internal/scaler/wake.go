package scaler

import (
	"context"
	"fmt"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// StopForResume retires idle runners while leaving busy runners to finish. An idle runner stops only once GitHub
// deregistered it or holds no registration of it, since a job can reach it as soon as it reconnects.
func (s *Scaler) StopForResume(ctx context.Context) error {
	s.scaleMu.Lock()
	defer s.scaleMu.Unlock()
	s.recovering = true
	var failed int
	for _, name := range s.idleNames() {
		if _, err := s.retire(ctx, name, logging.StopReasonHostResumed, true); err != nil {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d idle runners not stopped after wake", failed)
	}
	return nil
}

// EndRecovery allows fresh runners and reconciles the last desired count.
func (s *Scaler) EndRecovery(ctx context.Context) error {
	s.scaleMu.Lock()
	defer s.scaleMu.Unlock()
	s.recovering = false
	return s.reconcile(ctx)
}
