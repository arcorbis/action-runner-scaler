package scaler

import (
	"context"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

const onlineTimeout = 2 * time.Minute

func (s *Scaler) watchOnline(ctx context.Context, name string, started, launched time.Time, online, exited <-chan struct{}) {
	timer := time.NewTimer(time.Until(started.Add(onlineTimeout)))
	defer timer.Stop()
	deadline := timer.C
	for {
		select {
		case <-ctx.Done():
			return
		case <-exited:
			return
		case <-online:
			s.logger.Info("runner online", s.runnerAttributes(logging.EventRunnerOnline, name,
				logging.Seconds(logging.AttributeOnlineDuration, time.Since(started)))...)
			if s.config.Online != nil {
				s.config.Online(launched)
			}
			return
		case <-deadline:
			deadline = nil
			select {
			case <-ctx.Done():
				return
			case <-exited:
				return
			case <-online:
				// Prefer an available readiness signal over the warning.
				continue
			default:
				s.logger.Warn("runner offline", s.runnerAttributes(logging.EventRunnerOffline, name,
					logging.Seconds(logging.AttributeOfflineDuration, time.Since(started)))...)
			}
		}
	}
}
