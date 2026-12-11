package githubtest

import (
	"context"
	"slices"
	"sync"

	"github.com/actions/scaleset"
)

// Configs issues a JIT configuration whose encoded value is JIT, and records each call.
type Configs struct {
	// JIT is the encoded configuration of every call.
	JIT string
	// Err, when set, fails every call. NilConfig returns no configuration and no error. Config, when set, replaces the one of JIT.
	Err       error
	NilConfig bool
	Config    *scaleset.RunnerScaleSetJitRunnerConfig

	mu          sync.Mutex
	names       []string
	scaleSetIDs []int
}

// GenerateJitRunnerConfig records the runner name and the scale set ID, then answers as the fields state.
func (f *Configs) GenerateJitRunnerConfig(_ context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error) {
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

// Names returns the runner name of each call, in order.
func (f *Configs) Names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.names)
}

// ScaleSetIDs returns the scale set ID of each call, in order.
func (f *Configs) ScaleSetIDs() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.scaleSetIDs)
}
