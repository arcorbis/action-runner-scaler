package githubtest

import (
	"context"
	"slices"
	"sync"

	"github.com/actions/scaleset"
)

// Runners issues a JIT configuration whose encoded value is JIT, finds Found by name and removes runners. It records each call.
type Runners struct {
	// JIT is the encoded configuration of every call.
	JIT string
	// Err, when set, fails every GenerateJitRunnerConfig call. NilConfig returns no configuration and no error. Config, when set, replaces the one of JIT.
	Err       error
	NilConfig bool
	Config    *scaleset.RunnerScaleSetJitRunnerConfig
	// Found is the runner of every GetRunnerByName call; nil stands for no runner of that name. FindErr, when set, fails the call.
	Found   *scaleset.RunnerReference
	FindErr error
	// RemoveErr, when set, fails every RemoveRunner call.
	RemoveErr error

	mu          sync.Mutex
	names       []string
	scaleSetIDs []int
	found       []string
	removed     []int64
}

// GenerateJitRunnerConfig records the runner name and the scale set ID, then answers as the fields state.
func (f *Runners) GenerateJitRunnerConfig(_ context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, setting.Name)
	f.scaleSetIDs = append(f.scaleSetIDs, scaleSetID)
	switch {
	case f.Err != nil:
		return nil, f.Err
	case f.NilConfig:
		return nil, nil
	case f.Config != nil:
		return f.Config, nil
	}
	return &scaleset.RunnerScaleSetJitRunnerConfig{EncodedJITConfig: f.JIT}, nil
}

// GetRunnerByName records the name, then returns Found or FindErr.
func (f *Runners) GetRunnerByName(_ context.Context, name string) (*scaleset.RunnerReference, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.found = append(f.found, name)
	if f.FindErr != nil {
		return nil, f.FindErr
	}
	return f.Found, nil
}

// RemoveRunner records the runner ID, then returns RemoveErr.
func (f *Runners) RemoveRunner(_ context.Context, runnerID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, runnerID)
	return f.RemoveErr
}

// Names returns the runner name of each GenerateJitRunnerConfig call, in order.
func (f *Runners) Names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.names)
}

// ScaleSetIDs returns the scale set ID of each GenerateJitRunnerConfig call, in order.
func (f *Runners) ScaleSetIDs() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.scaleSetIDs)
}

// Looked returns the name of each GetRunnerByName call, in order.
func (f *Runners) Looked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.found)
}

// Removed returns the runner ID of each RemoveRunner call, in order.
func (f *Runners) Removed() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.removed)
}
