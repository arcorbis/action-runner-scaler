package scaler

import (
	"bytes"
	"context"
	"slices"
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
	// leftovers is what List returns; listErr, when set, replaces it.
	leftovers []string
	listErr   error
	waitErr   map[string]error
	stopErr   map[string]error
	stopped   []string
	waited    []string
	adopted   map[string]chan struct{}
	// cpusets is what CPUSet returns by name; a name absent from it gets the CPU of its rank in leftovers.
	cpusets   map[string][]int
	cpusetErr map[string]error
}

// CPUSet returns the cpuset set for the name, the error set for it, or one CPU by the rank of the name in leftovers.
func (f *fakeRuntime) CPUSet(_ context.Context, name string) ([]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.cpusetErr[name]; err != nil {
		return nil, err
	}
	if cpus, ok := f.cpusets[name]; ok {
		return slices.Clone(cpus), nil
	}
	return []int{slices.Index(f.leftovers, name)}, nil
}

// HostCPUs is not used by the scaler.
func (f *fakeRuntime) HostCPUs(context.Context) (int, error) { return testHostCPUs, nil }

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

// Stop records the name, then returns the error set for it, if any.
func (f *fakeRuntime) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, name)
	return f.stopErr[name]
}

// Wait returns the channel of an adopted container, created on first use, or the error set for the name.
func (f *fakeRuntime) Wait(_ context.Context, name string) (<-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.waitErr[name]; err != nil {
		return nil, err
	}
	f.waited = append(f.waited, name)
	if f.adopted == nil {
		f.adopted = map[string]chan struct{}{}
	}
	if _, ok := f.adopted[name]; !ok {
		f.adopted[name] = make(chan struct{})
	}
	return f.adopted[name], nil
}

// List returns the leftover names, or listErr.
func (f *fakeRuntime) List(context.Context, sizeclass.Name) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return slices.Clone(f.leftovers), nil
}

// Stopped returns the names passed to Stop, in order.
func (f *fakeRuntime) Stopped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stopped)
}

// Waited returns the names Wait succeeded for, in order.
func (f *fakeRuntime) Waited() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.waited)
}

// ExitAdopted simulates the exit of an adopted container.
func (f *fakeRuntime) ExitAdopted(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.adopted[name])
	delete(f.adopted, name)
}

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
	for name, done := range f.adopted {
		close(done)
		delete(f.adopted, name)
	}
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
