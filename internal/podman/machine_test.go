package podman_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/runner/runnertest"
)

const (
	testMachine = "podman-machine-default"
	idleDelay   = 5 * time.Minute
)

var _ runner.Runtime = (*podman.Machine)(nil)

var (
	inspectCall = "machine inspect --format {{.State}} " + testMachine
	startCall   = "machine start " + testMachine
	stopCall    = "machine stop " + testMachine
	psCall      = "ps --quiet"
)

type machineRig struct {
	commands *podmantest.Commands
	inner    *runnertest.Runtime
	machine  *podman.Machine
	logs     *loggingtest.Recorder

	mu      sync.Mutex
	stateAt []string
}

func newMachineRig(t *testing.T, state string) *machineRig {
	t.Helper()
	r := &machineRig{commands: &podmantest.Commands{State: state}, logs: loggingtest.New()}
	r.inner = &runnertest.Runtime{
		OnRun:     func(runner.Request) { r.recordState() },
		Leftovers: []string{"listed"},
	}
	machine, err := podman.NewMachine(testMachine, idleDelay, r.commands, r.inner)
	if err != nil {
		t.Fatal(err)
	}
	machine.Logger = r.logs.Logger()
	r.machine = machine
	t.Cleanup(r.inner.ExitAll)
	return r
}

// recordState keeps the state of the machine that an inner Run sees.
func (r *machineRig) recordState() {
	state := r.commands.CurrentState()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stateAt = append(r.stateAt, state)
}

func (r *machineRig) states() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.stateAt)
}

func (r *machineRig) runCount() int {
	return len(r.inner.Requests())
}

func named(name string) runner.Request {
	return runner.Request{Name: name}
}

func (r *machineRig) run(t *testing.T, name string) {
	t.Helper()
	if _, err := r.machine.Run(context.Background(), named(name)); err != nil {
		t.Fatal(err)
	}
}

// checkMachineEvent checks every record against the catalogue, and that the event was written once with the machine name.
func (r *machineRig) checkMachineEvent(t *testing.T, event string) loggingtest.Record {
	t.Helper()
	r.logs.CheckAll(t)
	records := r.logs.Events(event)
	if len(records) != 1 {
		t.Fatalf("%d %s records, want 1:\n%s", len(records), event, r.logs)
	}
	if got := records[0].Attributes["runner.machine.name"]; got.String() != testMachine {
		t.Errorf("runner.machine.name = %v, want %s", got, testMachine)
	}
	return records[0]
}

func assertCalls(t *testing.T, commands *podmantest.Commands, want ...string) {
	t.Helper()
	if got := commands.Calls(); !slices.Equal(got, want) {
		t.Fatalf("podman calls = %q, want %q", got, want)
	}
}

func TestFirstRunAfterIdleInspectsThenStartsOnceThenRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "stopped")
		r.run(t, "a")
		assertCalls(t, r.commands, inspectCall, startCall)
		if got := r.states(); !slices.Equal(got, []string{"running"}) {
			t.Fatalf("machine state at the inner Run = %q, want running", got)
		}
		r.checkMachineEvent(t, "machine.started")
	})
}

func TestRunWithTheMachineRunningDoesNotStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.run(t, "a")
		assertCalls(t, r.commands, inspectCall)
		if r.runCount() != 1 {
			t.Fatal("inner Run not called")
		}
	})
}

func TestEveryStateButRunningStarts(t *testing.T) {
	for _, state := range []string{"stopped", "starting", "", "Running"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newMachineRig(t, state)
				r.run(t, "a")
				if r.commands.Count(startCall) != 1 {
					t.Fatalf("calls = %q, want one start", r.commands.Calls())
				}
			})
		})
	}
}

func TestTwoConcurrentRunsOnAStoppedMachineStartOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "stopped")
		r.commands.Gate = make(chan struct{})
		var wg sync.WaitGroup
		for _, name := range []string{"a", "b"} {
			wg.Go(func() { r.run(t, name) })
		}
		// A goroutine blocked on the lock is not durably blocked, so the bubble cannot tell when both Runs are in.
		// Without the lock the second Run inspects within these yields.
		for range 1000 {
			runtime.Gosched()
		}
		close(r.commands.Gate)
		wg.Wait()
		if n := r.commands.Count(startCall); n != 1 {
			t.Fatalf("starts = %d, want 1; calls %q", n, r.commands.Calls())
		}
		if r.runCount() != 2 {
			t.Fatalf("inner Runs = %d, want 2", r.runCount())
		}
		for _, state := range r.states() {
			if state != "running" {
				t.Fatalf("an inner Run saw the machine %q", state)
			}
		}
	})
}

func TestLastContainerExitStopsAfterExactlyTheIdleDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.run(t, "a")
		r.inner.ExitName("a")
		synctest.Wait()
		time.Sleep(idleDelay - time.Nanosecond)
		synctest.Wait()
		if r.commands.Count(stopCall) != 0 {
			t.Fatal("stopped before the idle delay")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if n := r.commands.Count(stopCall); n != 1 {
			t.Fatalf("stops = %d at the idle delay, want 1", n)
		}
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		if n := r.commands.Count(stopCall); n != 1 {
			t.Fatalf("stops = %d later, want 1", n)
		}
		r.checkMachineEvent(t, "machine.stopped")
	})
}

func TestNoStopWhileAContainerRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.run(t, "a")
		r.run(t, "b")
		r.inner.ExitName("a")
		synctest.Wait()
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 0 {
			t.Fatal("stopped with a container left")
		}
		r.inner.ExitName("b")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 1 {
			t.Fatal("no stop after the last exit")
		}
	})
}

func TestRunDuringTheIdleDelayCancelsTheStopAndTheTimerRestartsAtTheNextZero(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.run(t, "a")
		r.inner.ExitName("a")
		synctest.Wait()
		time.Sleep(idleDelay - time.Second)
		r.run(t, "b")
		time.Sleep(2 * idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 0 {
			t.Fatal("stopped while b runs")
		}
		r.inner.ExitName("b")
		synctest.Wait()
		time.Sleep(idleDelay - time.Nanosecond)
		synctest.Wait()
		if r.commands.Count(stopCall) != 0 {
			t.Fatal("the delay did not restart at the second zero")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if r.commands.Count(stopCall) != 1 {
			t.Fatal("no stop after the second delay")
		}
	})
}

func TestRunAtTheMomentOfTheStopWaitsForItThenStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.run(t, "a")
		r.inner.ExitName("a")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		r.run(t, "b")
		assertCalls(t, r.commands, inspectCall, psCall, stopCall, inspectCall, startCall)
	})
}

func TestStartFailureReturnsTheErrorAndSkipsTheInnerRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "stopped")
		cause := errors.New("start-boom")
		r.commands.StartErr = cause
		_, err := r.machine.Run(context.Background(), named("a"))
		if !errors.Is(err, cause) {
			t.Fatalf("error = %v, want it to wrap %v", err, cause)
		}
		if !strings.Contains(err.Error(), testMachine) {
			t.Fatalf("error %q does not name the machine", err)
		}
		if r.runCount() != 0 {
			t.Fatal("inner Run called after a failed start")
		}
		// The failed Run holds no container: a later Run starts the machine again.
		r.commands.StartErr = nil
		r.run(t, "b")
		if r.commands.Count(startCall) != 2 {
			t.Fatalf("calls = %q, want two starts", r.commands.Calls())
		}
	})
}

func TestInspectFailureReturnsTheErrorAndSkipsTheInnerRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		cause := errors.New("inspect-boom")
		r.commands.InspectErr = cause
		_, err := r.machine.Run(context.Background(), named("a"))
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), testMachine) {
			t.Fatalf("error = %v, want it to wrap %v and name the machine", err, cause)
		}
		if r.runCount() != 0 || r.commands.Count(startCall) != 0 {
			t.Fatal("run or start after a failed inspect")
		}
	})
}

func TestInnerRunFailureReturnsTheErrorAndLeavesNoContainerCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		cause := errors.New("run-boom")
		r.inner.Fail = func(runner.Request) error { return cause }
		if _, err := r.machine.Run(context.Background(), named("a")); !errors.Is(err, cause) {
			t.Fatalf("error = %v, want %v", err, cause)
		}
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 1 {
			t.Fatalf("calls = %q, want a stop after the failed Run", r.commands.Calls())
		}
	})
}

func TestStopFailureIsLoggedAndTheNextRunInspectsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.commands.StopErr = errors.New("stop-boom")
		r.run(t, "a")
		r.inner.ExitName("a")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		failed := r.checkMachineEvent(t, "machine.stop.failed")
		if got := failed.Attributes["error.type"].String(); got != "*errors.errorString" {
			t.Fatalf("error.type = %q, want *errors.errorString", got)
		}
		if strings.Contains(r.logs.String(), "stop-boom") {
			t.Fatalf("the log holds the error message: %s", r.logs)
		}
		r.run(t, "b")
		assertCalls(t, r.commands, inspectCall, psCall, stopCall, inspectCall)
	})
}

func TestStopWaitAndListEnsureTheMachineThenDelegate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "stopped")
		ctx := context.Background()
		if err := r.machine.Stop(ctx, "x"); err != nil {
			t.Fatal(err)
		}
		r.commands.SetState("stopped")
		names, err := r.machine.List(ctx, "small")
		if err != nil || !slices.Equal(names, []string{"listed"}) {
			t.Fatalf("List = %q, %v", names, err)
		}
		r.commands.SetState("stopped")
		gone, err := r.machine.Wait(ctx, "y")
		if err != nil || gone == nil {
			t.Fatalf("Wait = %v, %v", gone, err)
		}
		if n := r.commands.Count(startCall); n != 3 {
			t.Fatalf("starts = %d, want 3; calls %q", n, r.commands.Calls())
		}
		stops, waits, lists := r.inner.Stopped(), r.inner.Waited(), r.inner.Listed()
		if !slices.Equal(stops, []string{"x"}) || !slices.Equal(waits, []string{"y"}) || !slices.Equal(lists, []runner.ClassName{"small"}) {
			t.Fatalf("delegation: stops %q waits %q lists %q", stops, waits, lists)
		}
		r.inner.ExitName("y")
		select {
		case <-gone:
		default:
			t.Fatal("Wait did not return the channel of the inner runtime")
		}
	})
}

func TestStopWaitAndListReturnTheStartErrorWithoutDelegating(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "stopped")
		cause := errors.New("start-boom")
		r.commands.StartErr = cause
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
		if len(r.inner.Stopped())+len(r.inner.Waited())+len(r.inner.Listed()) != 0 {
			t.Fatal("inner call after a failed start")
		}
	})
}

func TestAdoptedContainerKeepsTheMachineUpUntilItIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		if _, err := r.machine.Wait(context.Background(), "adopted"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 0 {
			t.Fatal("stopped with an adopted container")
		}
		assertCalls(t, r.commands, inspectCall)
		r.inner.ExitName("adopted")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 1 {
			t.Fatal("no stop after the adopted container left")
		}
	})
}

func TestWaitFailureLeavesNoContainerCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		cause := errors.New("wait-boom")
		r.inner.WaitErr = map[string]error{"adopted": cause}
		if _, err := r.machine.Wait(context.Background(), "adopted"); !errors.Is(err, cause) {
			t.Fatalf("error = %v", err)
		}
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 1 {
			t.Fatal("no stop after a failed Wait")
		}
	})
}

func TestIdleMachineEnsuredByListStopsAfterTheIdleDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "stopped")
		if _, err := r.machine.List(context.Background(), "small"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 1 {
			t.Fatalf("calls = %q, want a stop", r.commands.Calls())
		}
	})
}

// idle runs one container to its exit and lets the idle delay pass.
func (r *machineRig) idle(t *testing.T) {
	t.Helper()
	r.run(t, "a")
	r.inner.ExitName("a")
	synctest.Wait()
	time.Sleep(idleDelay)
	synctest.Wait()
}

func TestIdleExpiryWithAForeignContainerRunningDoesNotStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.commands.PS = "0123456789ab\n"
		r.idle(t)
		assertCalls(t, r.commands, inspectCall, psCall)
		r.checkMachineEvent(t, "machine.kept")
		// Nothing runs again until the next zero count.
		time.Sleep(10 * idleDelay)
		synctest.Wait()
		assertCalls(t, r.commands, inspectCall, psCall)
		r.commands.PS = ""
		r.run(t, "b")
		r.inner.ExitName("b")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
		if r.commands.Count(stopCall) != 1 {
			t.Fatalf("calls = %q, want a stop at the next zero with no foreign container", r.commands.Calls())
		}
	})
}

func TestIdleExpiryWithNoContainerStopsAfterTheCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, output := range []string{"", "\n", " \n"} {
			r := newMachineRig(t, "running")
			r.commands.PS = output
			r.idle(t)
			assertCalls(t, r.commands, inspectCall, psCall, stopCall)
		}
	})
}

func TestIdleExpiryWithAFailingPsDoesNotStopAndLogsTheError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, "running")
		r.commands.PSErr = errors.New("ps-boom")
		r.idle(t)
		assertCalls(t, r.commands, inspectCall, psCall)
		failed := r.checkMachineEvent(t, "machine.list.failed")
		if got := failed.Attributes["error.type"].String(); got != "*errors.errorString" {
			t.Fatalf("error.type = %q, want *errors.errorString", got)
		}
		if strings.Contains(r.logs.String(), "ps-boom") {
			t.Fatalf("the log holds the error message: %s", r.logs)
		}
	})
}

func TestNewRefusesBadInputsNamingThem(t *testing.T) {
	commands := &podmantest.Commands{}
	inner := &runnertest.Runtime{}
	tests := []struct {
		name     string
		machine  string
		delay    time.Duration
		commands podman.Commands
		inner    runner.Runtime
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
			m, err := podman.NewMachine(test.machine, test.delay, test.commands, test.inner)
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
		r := newMachineRig(t, "running")
		r.machine.Logger = nil
		r.commands.StopErr = errors.New("boom")
		r.run(t, "a")
		r.inner.ExitName("a")
		synctest.Wait()
		time.Sleep(idleDelay)
		synctest.Wait()
	})
}

// panickingCommands panics on `podman ps` and runs every other command on the fake.
type panickingCommands struct{ *podmantest.Commands }

func (c panickingCommands) Output(ctx context.Context, arguments ...string) (string, error) {
	if len(arguments) > 0 && arguments[0] == "ps" {
		panic("invented ps panic")
	}
	return c.Commands.Output(ctx, arguments...)
}

func TestAPanicInTheIdleTimerWritesScalerPanickedAndExitsWithTwo(t *testing.T) {
	if loggingtest.IsChild(t) {
		inner := &runnertest.Runtime{}
		machine, err := podman.NewMachine(testMachine, time.Millisecond, panickingCommands{&podmantest.Commands{State: "running"}}, inner)
		if err != nil {
			t.Fatal(err)
		}
		machine.Logger = loggingtest.StderrLogger(t)
		if _, err := machine.Run(context.Background(), named("a")); err != nil {
			t.Fatal(err)
		}
		inner.ExitName("a")
		time.Sleep(10 * time.Second)
		return
	}
	exit := loggingtest.RunChild(t)
	if exit.Code != 2 {
		t.Fatalf("exit code %d, want 2: %s", exit.Code, exit.Stderr)
	}
	var panicked []string
	for line := range strings.Lines(exit.Stderr) {
		if strings.Contains(line, `"event_name":"scaler.panicked"`) {
			panicked = append(panicked, line)
		}
	}
	if len(panicked) != 1 || !strings.Contains(panicked[0], `podman_test.panickingCommands.Output()`) || !strings.Contains(panicked[0], `(*Machine).expire(`) {
		t.Fatalf("scaler.panicked lines = %q, want one naming the command and the idle timer", panicked)
	}
}
