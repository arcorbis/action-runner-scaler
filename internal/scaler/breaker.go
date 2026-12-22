package scaler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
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

// Paused reports whether the class is paused after repeated early exits.
func (s *Scaler) Paused() bool {
	return s.breaker.isPaused(s.now())
}

func (s *Scaler) now() time.Time {
	if s.config.Now != nil {
		return s.config.Now()
	}
	return time.Now()
}

// earlyCount is what the breaker decided on an early exit.
type earlyCount struct {
	count  int
	pause  time.Duration
	paused bool
}

// countEarlyExit counts an early exit, which may pause the class.
func (s *Scaler) countEarlyExit() earlyCount {
	count, pause, paused := s.breaker.failed(s.now())
	return earlyCount{count: count, pause: pause, paused: paused}
}

// earlyExit logs the pause that an early exit started, and repairs the runtime.
func (s *Scaler) earlyExit(ctx context.Context, name string, early earlyCount) {
	if !early.paused {
		return
	}
	s.logger.Error("class paused after repeated early exits", s.runnerAttributes(logging.EventRunnerClassPaused, name,
		slog.Int(logging.AttributeEarlyExits, early.count),
		logging.Seconds(logging.AttributePauseDuration, early.pause))...)
	s.repair(context.WithoutCancel(ctx))
}

// repair repairs the runtime and pulls the image, within repairTimeout.
func (s *Scaler) repair(ctx context.Context) {
	if s.config.Repairer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, repairTimeout)
	defer cancel()
	s.config.Repairer.Repair(ctx, s.config.Class.Name, s.config.Image)
}
