package scalertest

import (
	"context"
	"slices"
	"sync"
)

// Configs issues JIT as the configuration of every runner and records each name.
type Configs struct {
	// JIT is the configuration of every call. An empty JIT stands for a service that issued none.
	JIT string
	// Err, when set, fails every call.
	Err error

	mu    sync.Mutex
	names []string
}

// JITConfig records the runner name, then returns JIT or Err.
func (f *Configs) JITConfig(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, name)
	if f.Err != nil {
		return "", f.Err
	}
	return f.JIT, nil
}

// Names returns the runner name of each call, in order.
func (f *Configs) Names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.names)
}
