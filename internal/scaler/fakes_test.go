package scaler

import (
	"bytes"
	"context"
	"sync"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

// sentinel stands for a JIT configuration. It must never leave Environment.
const sentinel = "sentinel-jit-0f3a9c71"

type fakeJobs struct {
	mu    sync.Mutex
	calls [][]int64
	err   error
}

func (f *fakeJobs) AcquireJobs(_ context.Context, requestIDs []int64) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]int64(nil), requestIDs...))
	if f.err != nil {
		return nil, f.err
	}
	return requestIDs, nil
}

func (f *fakeJobs) Calls() [][]int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]int64(nil), f.calls...)
}

type fakeConfigs struct {
	mu         sync.Mutex
	names      []string
	scaleSetID []int
	err        error
	config     *scaleset.RunnerScaleSetJitRunnerConfig
	nilConfig  bool
}

func (f *fakeConfigs) GenerateJitRunnerConfig(_ context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, setting.Name)
	f.scaleSetID = append(f.scaleSetID, scaleSetID)
	if f.err != nil {
		return nil, f.err
	}
	if f.nilConfig {
		return nil, nil
	}
	if f.config != nil {
		return f.config, nil
	}
	return &scaleset.RunnerScaleSetJitRunnerConfig{EncodedJITConfig: sentinel}, nil
}

func (f *fakeConfigs) Names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.names...)
}

type fakeRuntime struct {
	mu          sync.Mutex
	invocations []containerspec.Invocation
	exits       []chan struct{}
	exited      []bool
	// fail returns the error of a run, given its invocation.
	fail func(containerspec.Invocation) error
}

func (f *fakeRuntime) Run(_ context.Context, invocation containerspec.Invocation) (<-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(invocation); err != nil {
			return nil, err
		}
	}
	exited := make(chan struct{})
	f.invocations = append(f.invocations, invocation)
	f.exits = append(f.exits, exited)
	f.exited = append(f.exited, false)
	return exited, nil
}

// Stop records nothing: the scaler never stops a container.
func (f *fakeRuntime) Stop(context.Context, string) error { return nil }

// Wait returns a channel that is never closed: the scaler never adopts a container.
func (f *fakeRuntime) Wait(context.Context, string) (<-chan struct{}, error) {
	return make(chan struct{}), nil
}

// List returns no container.
func (f *fakeRuntime) List(context.Context, sizeclass.Name) ([]string, error) { return nil, nil }

func (f *fakeRuntime) Invocations() []containerspec.Invocation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]containerspec.Invocation(nil), f.invocations...)
}

// Exit simulates the exit of the container of the nth run.
func (f *fakeRuntime) Exit(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.exits[n])
	f.exited[n] = true
}

// ExitAll ends every container still running, so that no exit goroutine outlives its test.
func (f *fakeRuntime) ExitAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for n, done := range f.exited {
		if !done {
			close(f.exits[n])
			f.exited[n] = true
		}
	}
}

// syncBuffer is a log destination safe for the exit goroutines.
type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}
