package scalertest

import (
	"context"
	"slices"
	"sync"

	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// Registrations issues JIT as the configuration of every runner, and records each name issued and each name removed.
type Registrations struct {
	// JIT is the configuration of every call. An empty JIT stands for a service that issued none.
	JIT string
	// Err, when set, fails every JITConfig call.
	Err error
	// RemoveErr, when set, fails every Remove call. Unregistered makes Remove report that GitHub holds no such runner.
	RemoveErr    error
	Unregistered bool
	// Busy names the runners whose removal GitHub refuses because they run a job.
	Busy []string

	mu      sync.Mutex
	names   []string
	removed []string
}

// JITConfig records the runner name, then returns JIT or Err.
func (f *Registrations) JITConfig(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, name)
	if f.Err != nil {
		return "", f.Err
	}
	return f.JIT, nil
}

// Remove records the runner name, then answers as RemoveErr, Unregistered and Busy state.
func (f *Registrations) Remove(_ context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, name)
	if f.RemoveErr != nil {
		return false, f.RemoveErr
	}
	if f.Unregistered {
		return false, scaler.ErrNotRegistered
	}
	return !slices.Contains(f.Busy, name), nil
}

// Names returns the runner name of each JITConfig call, in order.
func (f *Registrations) Names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.names)
}

// Removed returns the runner name of each Remove call, in order.
func (f *Registrations) Removed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.removed)
}
