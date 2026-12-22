package runnertest

import (
	"context"
	"slices"
	"sync"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Runtime is a runner.Runtime that runs nothing. It records every call, and a runner exits when the test says so.
// The zero value is ready to use. Set the exported fields before the first call.
type Runtime struct {
	// OnRun, when set, is called at each Run, before Fail, with the lock of the runtime held.
	OnRun func(runner.Request)
	// Fail, when set, returns the error of a Run for its request.
	Fail func(runner.Request) error
	// Leftovers is what List returns for every class; ListErr, when set, replaces it. OnList, when set, replaces both.
	Leftovers []string
	ListErr   error
	OnList    func(runner.ClassName) ([]string, error)
	// Dead is what ListDead returns for every class.
	Dead []string
	// WaitErr and StopErr fail Wait and Stop for a name.
	WaitErr map[string]error
	StopErr map[string]error

	mu       sync.Mutex
	requests []runner.Request
	exits    []chan struct{}
	exited   []bool
	stopped  []string
	waited   []string
	listed   []runner.ClassName
	adopted  map[string]chan struct{}
}

var _ runner.Runtime = (*Runtime)(nil)

// Run records the request and returns a channel that Exit, ExitName or ExitAll closes.
func (f *Runtime) Run(_ context.Context, request runner.Request) (<-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.OnRun != nil {
		f.OnRun(request)
	}
	if f.Fail != nil {
		if err := f.Fail(request); err != nil {
			return nil, err
		}
	}
	exited := make(chan struct{})
	f.requests = append(f.requests, request)
	f.exits = append(f.exits, exited)
	f.exited = append(f.exited, false)
	return exited, nil
}

// Stop records the name, then returns the error set for it, if any.
func (f *Runtime) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, name)
	return f.StopErr[name]
}

// Wait returns the channel of an adopted runner, created on first use, or the error set for the name.
func (f *Runtime) Wait(_ context.Context, name string) (<-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.WaitErr[name]; err != nil {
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

// List records the class and returns what OnList returns, or the leftover names, or ListErr.
func (f *Runtime) List(_ context.Context, class runner.ClassName) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed = append(f.listed, class)
	if f.OnList != nil {
		return f.OnList(class)
	}
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	return slices.Clone(f.Leftovers), nil
}

// ListDead returns the dead names.
func (f *Runtime) ListDead(context.Context, runner.ClassName) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.Dead), nil
}

// Requests returns the requests of the successful runs, in order.
func (f *Runtime) Requests() []runner.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// Stopped returns the names passed to Stop, in order.
func (f *Runtime) Stopped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stopped)
}

// Waited returns the names Wait succeeded for, in order.
func (f *Runtime) Waited() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.waited)
}

// Listed returns the classes passed to List, in order.
func (f *Runtime) Listed() []runner.ClassName {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.listed)
}

// Exit ends the runner of the nth successful run. Ending a runner twice does nothing.
func (f *Runtime) Exit(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exitLocked(n)
}

// ExitName ends the last runner started under that name, or the adopted runner of that name.
func (f *Runtime) ExitName(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if done, ok := f.adopted[name]; ok {
		close(done)
		delete(f.adopted, name)
		return
	}
	for n := len(f.requests) - 1; n >= 0; n-- {
		if f.requests[n].Name == name {
			f.exitLocked(n)
			return
		}
	}
}

// ExitAll ends every runner still running, so that no goroutine outlives its test.
func (f *Runtime) ExitAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name, done := range f.adopted {
		close(done)
		delete(f.adopted, name)
	}
	for n := range f.exits {
		f.exitLocked(n)
	}
}

func (f *Runtime) exitLocked(n int) {
	if !f.exited[n] {
		close(f.exits[n])
		f.exited[n] = true
	}
}
