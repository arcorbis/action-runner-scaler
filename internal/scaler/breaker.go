package scaler

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	// earlyFailureLimit is the number of consecutive early exits that pauses a class.
	earlyFailureLimit = 3
	firstPause        = time.Minute
	longestPause      = 30 * time.Minute
	// repairTimeout bounds the whole repair, which may pull an image.
	repairTimeout = 10 * time.Minute
)

// breaker pauses a class whose runners keep exiting before they take a job.
// An early exit is the exit of a runner that took no job and that the scaler did not stop.
type breaker struct {
	mu          sync.Mutex
	failures    int
	pausedUntil time.Time
	// next is the length of the next pause.
	next time.Duration
}

// failed counts an early exit. It returns the count and the length of the pause when the class enters a pause.
func (b *breaker) failed(now time.Time) (count int, pause time.Duration, paused bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	if b.failures < earlyFailureLimit || now.Before(b.pausedUntil) {
		return b.failures, 0, false
	}
	pause = max(b.next, firstPause)
	b.next = min(pause*2, longestPause)
	b.pausedUntil = now.Add(pause)
	return b.failures, pause, true
}

// tookJob resets the count and the length of the next pause.
func (b *breaker) tookJob() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
	b.next = 0
}

func (b *breaker) isPaused(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return now.Before(b.pausedUntil)
}

func (s *Scaler) now() time.Time {
	if s.config.Now != nil {
		return s.config.Now()
	}
	return time.Now()
}

// earlyExit handles the exit of a runner that took no job and that the scaler did not stop.
func (s *Scaler) earlyExit(ctx context.Context, name string) {
	count, pause, paused := s.breaker.failed(s.now())
	if !paused {
		return
	}
	s.logger.Error("class paused after repeated early exits",
		slog.String("name", name),
		slog.String("class", string(s.config.Class.Name)),
		slog.Int("count", count),
		slog.Duration("pause", pause))
	s.repair(context.WithoutCancel(ctx))
}

// repair checks and repairs the container storage, then pulls the image. A failure of one step does not stop the next.
func (s *Scaler) repair(ctx context.Context) {
	if s.config.Repairer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, repairTimeout)
	defer cancel()
	for _, step := range [][]string{{"system", "check", "--repair"}, {"pull", s.config.Image}} {
		command := "podman " + strings.Join(step, " ")
		if _, err := s.config.Repairer.Output(ctx, step...); err != nil {
			s.logger.Warn("repair step failed", slog.String("command", command), slog.Any("error", err))
			continue
		}
		s.logger.Info("repair step done", slog.String("command", command))
	}
}
