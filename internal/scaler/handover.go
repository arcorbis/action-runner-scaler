package scaler

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// RetireIdle retires locally idle runners once job acquisition has stopped, all at once within ctx.
// GitHub guards against assignments that arrived after the last poll.
func (s *Scaler) RetireIdle(ctx context.Context) {
	var wg sync.WaitGroup
	for _, name := range s.idleNames() {
		wg.Go(func() { _, _ = s.retire(ctx, name, logging.StopReasonHandover, true) })
	}
	wg.Wait()
}

// idleNames returns the counted runners that hold no job and are not being stopped.
func (s *Scaler) idleNames() []string {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	var idle []string
	for name, entry := range s.counted {
		if !entry.busy && !entry.stopping {
			idle = append(idle, name)
		}
	}
	return idle
}

// retire stops a managed runner only once its registration can no longer accept a job: GitHub deregistered it, or,
// with unregisteredIdle, GitHub holds no registration of it. The runner is marked as stopping before the stop, so its
// exit is not taken for an early exit. A failure is logged and returned; a runner that GitHub reports busy is kept.
func (s *Scaler) retire(ctx context.Context, name, reason string, unregisteredIdle bool) (bool, error) {
	if name == s.config.Image || !runner.IsName(s.config.Host, s.config.Class.Name, name) {
		return false, nil
	}
	removed, err := s.config.Registrations.Remove(ctx, name)
	switch {
	case errors.Is(err, ErrNotRegistered):
		if !unregisteredIdle {
			return false, nil
		}
	case err != nil:
		s.logger.Error("runner not removed", s.runnerAttributes(logging.EventRunnerRemoveFailed, name, logging.Error(err))...)
		s.metrics.RegistrationError(err)
		return false, err
	case !removed:
		return false, nil
	default:
		s.logger.Info("runner removed", s.runnerAttributes(logging.EventRunnerRemoved, name)...)
	}
	s.setStopping(name, true)
	if err := s.config.Runtime.Stop(ctx, name); err != nil {
		s.setStopping(name, false)
		s.logger.Error("runner stop failed", s.runnerAttributes(logging.EventRunnerStopFailed, name, logging.Error(err))...)
		return false, err
	}
	s.logger.Info("runner stopped", s.runnerAttributes(logging.EventRunnerStopped, name, slog.String(logging.AttributeStopReason, reason))...)
	return true, nil
}

func (s *Scaler) setStopping(name string, stopping bool) {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	if entry, ok := s.counted[name]; ok {
		entry.stopping = stopping
	}
}
