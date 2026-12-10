package machine

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

const (
	testMachine = "podman-machine-default"
	idleDelay   = 5 * time.Minute
)

var _ scaler.Runtime = (*Machine)(nil)

var (
	inspectCall = "machine inspect --format {{.State}} " + testMachine
	startCall   = "machine start " + testMachine
	stopCall    = "machine stop " + testMachine
	psCall      = "ps --quiet"
)

// fakeCommands is a podman whose machine has a state. A start takes startTime on the clock.
type fakeCommands struct {
	mu       sync.Mutex
	calls    []string
	state    string
	startErr error
	stopErr  error
	inspect  error
	// ps is the output of `podman ps --quiet`; psErr fails it.
	ps    string
	psErr error
	// gate, when not nil, holds every start until it is closed.
	gate chan struct{}
}

func (f *fakeCommands) Output(_ context.Context, arguments ...string) (string, error) {
	call := strings.Join(arguments, " ")
	f.mu.Lock()
	f.calls = append(f.calls, call)
	state, startErr, stopErr, inspectErr := f.state, f.startErr, f.stopErr, f.inspect
	ps, psErr := f.ps, f.psErr
	f.mu.Unlock()
	switch call {
	case inspectCall:
		return state + "\n", inspectErr
	case psCall:
		return ps, psErr
	case startCall:
		f.awaitGate()
		if startErr != nil {
			return "", startErr
		}
		f.setState("running")
		return "", nil
	case stopCall:
		if stopErr != nil {
			return "", stopErr
		}
		f.setState("stopped")
		return "", nil
	}
	return "", errors.New("unexpected call " + call)
}

// awaitGate holds a start until the gate, if there is one, is open.
func (f *fakeCommands) awaitGate() {
	f.mu.Lock()
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
}

func (f *fakeCommands) setState(state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = state
}

func (f *fakeCommands) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeCommands) count(call string) int {
	n := 0
	for _, c := range f.Calls() {
		if c == call {
			n++
		}
	}
	return n
}

// fakeRuntime records the calls and the machine state seen at each Run.
type fakeRuntime struct {
	commands *fakeCommands
	mu       sync.Mutex
	runs     []string
	stateAt  []string
	exits    map[string]chan struct{}
	runErr   error
	waitErr  error
	waits    []string
	stops    []string
	lists    []sizeclass.Name
	cpuSets  []string
	// hostCalls counts the HostCPUs calls.
	hostCalls int
	waitExit  chan struct{}
	closed    []string
	// waitClosed is set once waitExit is closed.
	waitClosed bool
}

func newFakeRuntime(commands *fakeCommands) *fakeRuntime {
	return &fakeRuntime{commands: commands, exits: map[string]chan struct{}{}}
}

func (f *fakeRuntime) Run(_ context.Context, invocation containerspec.Invocation) (<-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := invocation.Arguments[0]
	f.runs = append(f.runs, name)
	f.commands.mu.Lock()
	f.stateAt = append(f.stateAt, f.commands.state)
	f.commands.mu.Unlock()
	if f.runErr != nil {
		return nil, f.runErr
	}
	exited := make(chan struct{})
	f.exits[name] = exited
	return exited, nil
}

func (f *fakeRuntime) exit(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exitLocked(name)
}

func (f *fakeRuntime) exitLocked(name string) {
	if exited := f.exits[name]; !slices.Contains(f.closed, name) {
		f.closed = append(f.closed, name)
		close(exited)
	}
}

// finish ends every container that still runs, so that no goroutine outlives the bubble.
func (f *fakeRuntime) finish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for name := range f.exits {
		f.exitLocked(name)
	}
	if f.waitExit != nil && !f.waitClosed {
		f.waitClosed = true
		close(f.waitExit)
	}
}

func (f *fakeRuntime) Stop(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, name)
	return nil
}

func (f *fakeRuntime) Wait(_ context.Context, name string) (<-chan struct{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waits = append(f.waits, name)
	if f.waitErr != nil {
		return nil, f.waitErr
	}
	return f.waitExit, nil
}

func (f *fakeRuntime) List(_ context.Context, class sizeclass.Name) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, class)
	return []string{"listed"}, nil
}

func (f *fakeRuntime) CPUSet(_ context.Context, name string) ([]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cpuSets = append(f.cpuSets, name)
	return []int{4, 5}, nil
}

func (f *fakeRuntime) HostCPUs(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hostCalls++
	return 6, nil
}

func (f *fakeRuntime) closeWait() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waitClosed = true
	close(f.waitExit)
}

func (f *fakeRuntime) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

type rig struct {
	commands *fakeCommands
	inner    *fakeRuntime
	machine  *Machine
}

func newRig(t *testing.T, state string) *rig {
	t.Helper()
	commands := &fakeCommands{state: state}
	inner := newFakeRuntime(commands)
	machine, err := New(testMachine, idleDelay, commands, inner)
	if err != nil {
		t.Fatal(err)
	}
	machine.Logger = slog.New(slog.DiscardHandler)
	t.Cleanup(inner.finish)
	return &rig{commands: commands, inner: inner, machine: machine}
}

func invocation(name string) containerspec.Invocation {
	return containerspec.Invocation{Arguments: []string{name}}
}

func (r *rig) run(t *testing.T, name string) {
	t.Helper()
	if _, err := r.machine.Run(context.Background(), invocation(name)); err != nil {
		t.Fatal(err)
	}
}

func assertCalls(t *testing.T, commands *fakeCommands, want ...string) {
	t.Helper()
	if got := commands.Calls(); !slices.Equal(got, want) {
		t.Fatalf("podman calls = %q, want %q", got, want)
	}
}

func TestFirstRunAfterIdleInspectsThenStartsOnceThenRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		r.run(t, "a")
		assertCalls(t, r.commands, inspectCall, startCall)
		if got := r.inner.stateAt; !slices.Equal(got, []string{"running"}) {
			t.Fatalf("machine state at the inner Run = %q, want running", got)
		}
	})
}

func TestRunWithTheMachineRunningDoesNotStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.run(t, "a")
		assertCalls(t, r.commands, inspectCall)
		if r.inner.runCount() != 1 {
			t.Fatal("inner Run not called")
		}
	})
}

func TestEveryStateButRunningStarts(t *testing.T) {
	for _, state := range []string{"stopped", "starting", "", "Running"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, state)
				r.run(t, "a")
				if r.commands.count(startCall) != 1 {
					t.Fatalf("calls = %q, want one start", r.commands.Calls())
				}
			})
		})
	}
}

func TestTwoConcurrentRunsOnAStoppedMachineStartOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		r.commands.gate = make(chan struct{})
		var wg sync.WaitGroup
		for _, name := range []string{"a", "b"} {
			wg.Go(func() { r.run(t, name) })
		}
		// A goroutine blocked on the lock is not durably blocked, so the bubble cannot tell when both Runs are in.
		// Without the lock the second Run inspects within these yields.
		for range 1000 {
			runtime.Gosched()
		}
		close(r.commands.gate)
		wg.Wait()
		if n := r.commands.count(startCall); n != 1 {
			t.Fatalf("starts = %d, want 1; calls %q", n, r.commands.Calls())
		}
		if r.inner.runCount() != 2 {
			t.Fatalf("inner Runs = %d, want 2", r.inner.runCount())
		}
		for _, state := range r.inner.stateAt {
			if state != "running" {
				t.Fatalf("an inner Run saw the machine %q", state)
			}
		}
	})
}

func TestLastContainerExitStopsAfterExactlyTheIdleDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.run(t, "a")
		r.inner.exit("a")
		synctest.Wait()
		time.Sleep(idleDelay - time.Nanosecond)
		synctest.Wait()
		if r.commands.count(stopCall) != 0 {
			t.Fatal("stopped before the idle delay")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if n := r.commands.count(stopCall); n != 1 {
			t.Fatalf("stops = %d at the idle delay, want 1", n)
		}
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		if n := r.commands.count(stopCall); n != 1 {
			t.Fatalf("stops = %d later, want 1", n)
		}
	})
}

func TestNoStopWhileAContainerRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.run(t, "a")
		r.run(t, "b")
		r.inner.exit("a")
		synctest.Wait()
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 0 {
			t.Fatal("stopped with a container left")
		}
		r.inner.exit("b")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 1 {
			t.Fatal("no stop after the last exit")
		}
	})
}

func TestRunDuringTheIdleDelayCancelsTheStopAndTheTimerRestartsAtTheNextZero(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.run(t, "a")
		r.inner.exit("a")
		synctest.Wait()
		time.Sleep(idleDelay - time.Second)
		r.run(t, "b")
		time.Sleep(2 * idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 0 {
			t.Fatal("stopped while b runs")
		}
		r.inner.exit("b")
		synctest.Wait()
		time.Sleep(idleDelay - time.Nanosecond)
		synctest.Wait()
		if r.commands.count(stopCall) != 0 {
			t.Fatal("the delay did not restart at the second zero")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if r.commands.count(stopCall) != 1 {
			t.Fatal("no stop after the second delay")
		}
	})
}

func TestRunAtTheMomentOfTheStopWaitsForItThenStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.run(t, "a")
		r.inner.exit("a")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		r.run(t, "b")
		assertCalls(t, r.commands, inspectCall, psCall, stopCall, inspectCall, startCall)
	})
}

func TestStartFailureReturnsTheErrorAndSkipsTheInnerRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		cause := errors.New("start-boom")
		r.commands.startErr = cause
		_, err := r.machine.Run(context.Background(), invocation("a"))
		if !errors.Is(err, cause) {
			t.Fatalf("error = %v, want it to wrap %v", err, cause)
		}
		if !strings.Contains(err.Error(), testMachine) {
			t.Fatalf("error %q does not name the machine", err)
		}
		if r.inner.runCount() != 0 {
			t.Fatal("inner Run called after a failed start")
		}
		// The failed Run holds no container: a later Run starts the machine again.
		r.commands.startErr = nil
		r.run(t, "b")
		if r.commands.count(startCall) != 2 {
			t.Fatalf("calls = %q, want two starts", r.commands.Calls())
		}
	})
}

func TestInspectFailureReturnsTheErrorAndSkipsTheInnerRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		cause := errors.New("inspect-boom")
		r.commands.inspect = cause
		_, err := r.machine.Run(context.Background(), invocation("a"))
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), testMachine) {
			t.Fatalf("error = %v, want it to wrap %v and name the machine", err, cause)
		}
		if r.inner.runCount() != 0 || r.commands.count(startCall) != 0 {
			t.Fatal("run or start after a failed inspect")
		}
	})
}

func TestInnerRunFailureReturnsTheErrorAndLeavesNoContainerCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		cause := errors.New("run-boom")
		r.inner.runErr = cause
		if _, err := r.machine.Run(context.Background(), invocation("a")); !errors.Is(err, cause) {
			t.Fatalf("error = %v, want %v", err, cause)
		}
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 1 {
			t.Fatalf("calls = %q, want a stop after the failed Run", r.commands.Calls())
		}
	})
}

func TestStopFailureIsLoggedAndTheNextRunInspectsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs strings.Builder
		r := newRig(t, "running")
		r.machine.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		r.commands.stopErr = errors.New("stop-boom")
		r.run(t, "a")
		r.inner.exit("a")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		if !strings.Contains(logs.String(), "stop-boom") || !strings.Contains(logs.String(), testMachine) {
			t.Fatalf("log %q lacks the failure or the machine", logs.String())
		}
		r.run(t, "b")
		assertCalls(t, r.commands, inspectCall, psCall, stopCall, inspectCall)
	})
}

func TestStopWaitAndListEnsureTheMachineThenDelegate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		r.inner.waitExit = make(chan struct{})
		ctx := context.Background()
		if err := r.machine.Stop(ctx, "x"); err != nil {
			t.Fatal(err)
		}
		r.commands.setState("stopped")
		names, err := r.machine.List(ctx, "small")
		if err != nil || !slices.Equal(names, []string{"listed"}) {
			t.Fatalf("List = %q, %v", names, err)
		}
		r.commands.setState("stopped")
		gone, err := r.machine.Wait(ctx, "y")
		if err != nil || gone != r.inner.waitExit {
			t.Fatalf("Wait = %v, %v", gone, err)
		}
		if n := r.commands.count(startCall); n != 3 {
			t.Fatalf("starts = %d, want 3; calls %q", n, r.commands.Calls())
		}
		if !slices.Equal(r.inner.stops, []string{"x"}) || !slices.Equal(r.inner.waits, []string{"y"}) || !slices.Equal(r.inner.lists, []sizeclass.Name{"small"}) {
			t.Fatalf("delegation: stops %q waits %q lists %q", r.inner.stops, r.inner.waits, r.inner.lists)
		}
	})
}

func TestStopWaitAndListReturnTheStartErrorWithoutDelegating(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		cause := errors.New("start-boom")
		r.commands.startErr = cause
		ctx := context.Background()
		if err := r.machine.Stop(ctx, "x"); !errors.Is(err, cause) {
			t.Fatalf("Stop error = %v", err)
		}
		if _, err := r.machine.List(ctx, "small"); !errors.Is(err, cause) {
			t.Fatalf("List error = %v", err)
		}
		if _, err := r.machine.Wait(ctx, "y"); !errors.Is(err, cause) {
			t.Fatalf("Wait error = %v", err)
		}
		if len(r.inner.stops)+len(r.inner.waits)+len(r.inner.lists) != 0 {
			t.Fatal("inner call after a failed start")
		}
	})
}

func TestAdoptedContainerKeepsTheMachineUpUntilItIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.inner.waitExit = make(chan struct{})
		if _, err := r.machine.Wait(context.Background(), "adopted"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 0 {
			t.Fatal("stopped with an adopted container")
		}
		r.inner.closeWait()
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 1 {
			t.Fatal("no stop after the adopted container left")
		}
	})
}

func TestWaitFailureLeavesNoContainerCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		cause := errors.New("wait-boom")
		r.inner.waitErr = cause
		if _, err := r.machine.Wait(context.Background(), "adopted"); !errors.Is(err, cause) {
			t.Fatalf("error = %v", err)
		}
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 1 {
			t.Fatal("no stop after a failed Wait")
		}
	})
}

func TestIdleMachineEnsuredByListStopsAfterTheIdleDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		if _, err := r.machine.List(context.Background(), "small"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 1 {
			t.Fatalf("calls = %q, want a stop", r.commands.Calls())
		}
	})
}

// idle runs one container to its exit and lets the idle delay pass.
func (r *rig) idle(t *testing.T) {
	t.Helper()
	r.run(t, "a")
	r.inner.exit("a")
	synctest.Wait()
	time.Sleep(idleDelay)
	synctest.Wait()
}

func TestIdleExpiryWithAForeignContainerRunningDoesNotStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.commands.ps = "0123456789ab\n"
		r.idle(t)
		assertCalls(t, r.commands, inspectCall, psCall)
		// Nothing runs again until the next zero count.
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		assertCalls(t, r.commands, inspectCall, psCall)
		r.commands.ps = ""
		r.run(t, "b")
		r.inner.exit("b")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.count(stopCall) != 1 {
			t.Fatalf("calls = %q, want a stop at the next zero with no foreign container", r.commands.Calls())
		}
	})
}

func TestIdleExpiryWithNoContainerStopsAfterTheCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, output := range []string{"", "\n", " \n"} {
			r := newRig(t, "running")
			r.commands.ps = output
			r.idle(t)
			assertCalls(t, r.commands, inspectCall, psCall, stopCall)
		}
	})
}

func TestIdleExpiryWithAFailingPsDoesNotStopAndLogsTheError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs strings.Builder
		r := newRig(t, "running")
		r.machine.Logger = slog.New(slog.NewTextHandler(&logs, nil))
		r.commands.psErr = errors.New("ps-boom")
		r.idle(t)
		assertCalls(t, r.commands, inspectCall, psCall)
		if !strings.Contains(logs.String(), "ps-boom") || !strings.Contains(logs.String(), testMachine) {
			t.Fatalf("log %q lacks the failure or the machine", logs.String())
		}
	})
}

func TestNewRefusesBadInputsNamingThem(t *testing.T) {
	commands := &fakeCommands{}
	inner := newFakeRuntime(commands)
	tests := []struct {
		name     string
		machine  string
		delay    time.Duration
		commands Commands
		inner    scaler.Runtime
		want     string
	}{
		{"no name", "", idleDelay, commands, inner, "name"},
		{"zero delay", testMachine, 0, commands, inner, "idle delay"},
		{"negative delay", testMachine, -time.Second, commands, inner, "idle delay"},
		{"no commands", testMachine, idleDelay, nil, inner, "Commands"},
		{"no runtime", testMachine, idleDelay, commands, nil, "runtime"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m, err := New(test.machine, test.delay, test.commands, test.inner)
			if err == nil || m != nil {
				t.Fatalf("New = %v, %v, want an error", m, err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not name %q", err, test.want)
			}
		})
	}
}

func TestNilLoggerDiscards(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "running")
		r.machine.Logger = nil
		r.commands.stopErr = errors.New("boom")
		r.run(t, "a")
		r.inner.exit("a")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
	})
}

func TestCPUSetAndHostCPUsEnsureTheMachineThenDelegate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		ctx := context.Background()
		cpus, err := r.machine.CPUSet(ctx, "x")
		if err != nil || !slices.Equal(cpus, []int{4, 5}) {
			t.Fatalf("CPUSet = %v, %v", cpus, err)
		}
		r.commands.setState("stopped")
		host, err := r.machine.HostCPUs(ctx)
		if err != nil || host != 6 {
			t.Fatalf("HostCPUs = %d, %v", host, err)
		}
		if n := r.commands.count(startCall); n != 2 {
			t.Fatalf("starts = %d, want 2; calls %q", n, r.commands.Calls())
		}
		if !slices.Equal(r.inner.cpuSets, []string{"x"}) || r.inner.hostCalls != 1 {
			t.Fatalf("delegation: cpuSets %q hostCalls %d", r.inner.cpuSets, r.inner.hostCalls)
		}
	})
}

func TestCPUSetAndHostCPUsReturnTheStartErrorWithoutDelegating(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, "stopped")
		cause := errors.New("start-boom")
		r.commands.startErr = cause
		ctx := context.Background()
		if _, err := r.machine.CPUSet(ctx, "x"); !errors.Is(err, cause) {
			t.Fatalf("CPUSet error = %v", err)
		}
		if _, err := r.machine.HostCPUs(ctx); !errors.Is(err, cause) {
			t.Fatalf("HostCPUs error = %v", err)
		}
		if len(r.inner.cpuSets)+r.inner.hostCalls != 0 {
			t.Fatal("inner call after a failed start")
		}
	})
}
