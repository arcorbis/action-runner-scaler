package cli

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

type recoveryClass interface {
	Runners() (int, int)
	StopForResume(context.Context) error
	EndRecovery(context.Context) error
}
type recoveryMachine interface {
	ClockLag(context.Context, time.Time) (time.Duration, error)
	Restart(context.Context) error
	RecoverLost(context.Context) (bool, error)
}
type registeredClass struct {
	name    string
	class   recoveryClass
	machine bool
	pending bool
}
type recovery struct {
	mu                                   sync.Mutex
	classes                              []registeredClass
	machine                              recoveryMachine
	logger                               *slog.Logger
	machineName                          string
	wake                                 time.Time
	active, restartPending, clockPending bool
}

func (r *recovery) add(ctx context.Context, name string, c recoveryClass, machine bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active {
		if err := c.StopForResume(ctx); err != nil {
			return err
		}
	}
	r.classes = append(r.classes, registeredClass{name: name, class: c, machine: machine, pending: r.active})
	return nil
}
func (r *recovery) remove(c recoveryClass) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.classes = slices.DeleteFunc(r.classes, func(current registeredClass) bool { return current.class == c })
}
func (r *recovery) hostResumed(ctx context.Context, now time.Time, duration time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wake = now
	r.logger.Warn("host resumed", logging.Event(logging.EventHostResumed), logging.Seconds(logging.AttributeHostSleepDuration, duration))
	return r.resumeLocked(ctx, now)
}

// busy returns the number of busy runners of every class.
func (r *recovery) busy() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, entry := range r.classes {
		_, busy := entry.class.Runners()
		total += busy
	}
	return total
}

// online reports recovery once a runner launched after the wake is online and its class is ready.
func (r *recovery) online(name string, started time.Time) {
	onlineAt := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wake.IsZero() || started.Before(r.wake) {
		return
	}
	for _, entry := range r.classes {
		if entry.name == name {
			if entry.pending {
				return
			}
			r.logger.Info("host recovered", logging.Event(logging.EventHostRecovered), logging.Seconds(logging.AttributeRecoveryDuration, onlineAt.Sub(r.wake)))
			r.wake = time.Time{}
			return
		}
	}
}
func (r *recovery) resume(ctx context.Context, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.resumeLocked(ctx, now)
}
func (r *recovery) resumeLocked(ctx context.Context, now time.Time) error {
	var failures []error
	r.clockPending = r.machine != nil
	if r.clockPending {
		if err := r.checkClock(ctx, now); err != nil {
			failures = append(failures, err)
		}
	}
	r.active = true
	for i := range r.classes {
		r.classes[i].pending = true
		if err := r.classes[i].class.StopForResume(ctx); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
func (r *recovery) poll(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active {
		return nil
	}
	var failures []error
	machineReady := true
	for i := range r.classes {
		entry := &r.classes[i]
		if !entry.pending {
			continue
		}
		if err := entry.class.StopForResume(ctx); err != nil {
			failures = append(failures, err)
			if entry.machine {
				machineReady = false
			}
			continue
		}
		idle, busy := entry.class.Runners()
		if entry.machine {
			if idle != 0 || ((r.restartPending || r.clockPending) && busy != 0) {
				machineReady = false
			}
			continue
		}
		if idle == 0 {
			entry.pending = false
			if err := entry.class.EndRecovery(ctx); err != nil {
				failures = append(failures, err)
			}
		}
	}
	if r.clockPending {
		if err := r.checkClock(ctx, time.Now()); err != nil {
			failures = append(failures, err)
			machineReady = false
		}
	}
	if machineReady {
		if r.restartPending {
			if err := r.machine.Restart(ctx); err != nil {
				return errors.Join(append(failures, err)...)
			}
			r.restartPending = false
			r.logger.Info("machine restarted", logging.Event(logging.EventMachineRestarted))
		}
		for i := range r.classes {
			entry := &r.classes[i]
			if entry.machine && entry.pending {
				entry.pending = false
				if err := entry.class.EndRecovery(ctx); err != nil {
					failures = append(failures, err)
				}
			}
		}
	}
	r.active = false
	for _, entry := range r.classes {
		if entry.pending {
			r.active = true
			break
		}
	}
	return errors.Join(failures...)
}

func (r *recovery) checkClock(ctx context.Context, now time.Time) error {
	lag, err := r.machine.ClockLag(ctx, now)
	if err != nil {
		return err
	}
	r.clockPending = false
	if lag > 30*time.Second {
		r.restartPending = true
		r.logger.Warn("machine clock skewed", logging.Event(logging.EventMachineClockSkewed), logging.Seconds(logging.AttributeMachineClockSkew, lag))
	}
	return nil
}

// check finds a lost machine and advances any pending recovery.
func (r *recovery) check(ctx context.Context) error {
	r.mu.Lock()
	if r.machine != nil {
		lost, err := r.machine.RecoverLost(ctx)
		if lost {
			busy := 0
			for _, entry := range r.classes {
				if !entry.machine {
					continue
				}
				_, n := entry.class.Runners()
				busy += n
			}
			r.logger.Warn("machine lost", logging.Event(logging.EventMachineLost), slog.String(logging.AttributeMachineName, r.machineName), slog.Int(logging.AttributeBusyCount, busy))
			r.active = true
			for i := range r.classes {
				entry := &r.classes[i]
				if !entry.machine {
					continue
				}
				entry.pending = true
				if err := entry.class.StopForResume(ctx); err != nil {
					r.mu.Unlock()
					return err
				}
			}
		}
		if err != nil {
			r.mu.Unlock()
			return err
		}
	}
	r.mu.Unlock()
	return r.poll(ctx)
}
