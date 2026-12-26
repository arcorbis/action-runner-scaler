package podmantest

import (
	"context"
	"slices"
	"strings"
	"sync"
)

const (
	// Running and Stopped are the machine states that a start and a stop leave.
	Running = "running"
	Stopped = "stopped"
)

// Commands is a podman whose machine has a state. It records every call as its joined arguments.
// `machine inspect` reports State, `machine start` sets it to Running, `machine stop` to Stopped, and `ps --quiet` returns PS.
// Any other call returns no output and no error.
// Set the exported fields before the first call.
type Commands struct {
	State      string
	Clock      string
	InspectErr error
	StartErr   error
	StopErr    error
	PS         string
	PSErr      error
	// Silent holds every `ps --quiet` until its context ends, as a frozen machine does.
	Silent bool
	// Gate, when not nil, holds every machine start until it is closed.
	Gate chan struct{}

	mu    sync.Mutex
	calls []string
}

// Output records the call and answers it as the type comment states.
func (f *Commands) Output(ctx context.Context, arguments ...string) (string, error) {
	call := strings.Join(arguments, " ")
	f.mu.Lock()
	f.calls = append(f.calls, call)
	state, gate, silent := f.State, f.Gate, f.Silent
	inspectErr, startErr, stopErr, ps, psErr := f.InspectErr, f.StartErr, f.StopErr, f.PS, f.PSErr
	f.mu.Unlock()
	switch {
	case slices.Equal(arguments[:min(2, len(arguments))], []string{"machine", "inspect"}):
		return state + "\n", inspectErr
	case slices.Equal(arguments[:min(2, len(arguments))], []string{"machine", "start"}):
		if gate != nil {
			<-gate
		}
		if startErr != nil {
			return "", startErr
		}
		f.SetState(Running)
		return "", nil
	case slices.Equal(arguments[:min(2, len(arguments))], []string{"machine", "stop"}):
		if stopErr != nil {
			return "", stopErr
		}
		f.SetState(Stopped)
		return "", nil
	case slices.Equal(arguments[:min(2, len(arguments))], []string{"machine", "ssh"}):
		return f.Clock, nil
	case call == "ps --quiet" && silent:
		<-ctx.Done()
		return "", ctx.Err()
	case call == "ps --quiet":
		return ps, psErr
	}
	return "", nil
}

// SetSilent changes whether the machine answers.
func (f *Commands) SetSilent(silent bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Silent = silent
}

// CurrentState returns the state of the machine.
func (f *Commands) CurrentState() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.State
}

// Calls returns the calls, each as its joined arguments, in order.
func (f *Commands) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Count returns the number of calls equal to call.
func (f *Commands) Count(call string) int {
	n := 0
	for _, c := range f.Calls() {
		if c == call {
			n++
		}
	}
	return n
}

// SetState sets the state of the machine.
func (f *Commands) SetState(state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.State = state
}
