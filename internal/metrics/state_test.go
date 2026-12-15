package metrics_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// fakeClass is the state of a class, as its scaler reports it.
type fakeClass struct {
	mu              sync.Mutex
	available, busy int
	paused          bool
}

func (c *fakeClass) Runners() (available, busy int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.available, c.busy
}

func (c *fakeClass) Paused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused
}

func (c *fakeClass) set(available, busy int, paused bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.available, c.busy, c.paused = available, busy, paused
}

// fakeMachine answers each Load with its fields, records the deadline of each call and counts the calls.
// A hung machine answers only once the context ends.
type fakeMachine struct {
	mu        sync.Mutex
	load      runner.Load
	running   bool
	err       error
	hung      bool
	calls     int
	deadlines []time.Time
}

func (m *fakeMachine) Load(ctx context.Context) (runner.Load, bool, error) {
	m.mu.Lock()
	m.calls++
	deadline, _ := ctx.Deadline()
	m.deadlines = append(m.deadlines, deadline)
	hung, load, running, err := m.hung, m.load, m.running, m.err
	m.mu.Unlock()
	if hung {
		<-ctx.Done()
		return runner.Load{}, false, ctx.Err()
	}
	return load, running, err
}

func (m *fakeMachine) answer(load runner.Load, running bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load, m.running, m.err = load, running, err
}

func TestTheRunnersAndThePauseOfAClassAreReadAtEachScrape(t *testing.T) {
	registry, _ := newRegistry(t)
	small := &fakeClass{}
	small.set(2, 1, false)
	registry.AddClass("small", small)
	compare(t, registry, `
# HELP cicd_worker_count Number of runners of the class, by state: available waits for a job, busy runs one.
# TYPE cicd_worker_count gauge
cicd_worker_count{cicd_worker_state="available",runner_class="small"} 2
cicd_worker_count{cicd_worker_state="busy",runner_class="small"} 1
# HELP runner_scaler_class_paused 1 while the class is paused after repeated early exits, 0 otherwise.
# TYPE runner_scaler_class_paused gauge
runner_scaler_class_paused{runner_class="small"} 0
`, "cicd_worker_count", "runner_scaler_class_paused")

	small.set(0, 3, true)
	compare(t, registry, `
# HELP cicd_worker_count Number of runners of the class, by state: available waits for a job, busy runs one.
# TYPE cicd_worker_count gauge
cicd_worker_count{cicd_worker_state="available",runner_class="small"} 0
cicd_worker_count{cicd_worker_state="busy",runner_class="small"} 3
# HELP runner_scaler_class_paused 1 while the class is paused after repeated early exits, 0 otherwise.
# TYPE runner_scaler_class_paused gauge
runner_scaler_class_paused{runner_class="small"} 1
`, "cicd_worker_count", "runner_scaler_class_paused")
}

const loadHelp = `
# HELP runner_scaler_machine_load1 Load average over one minute of the machine that runs the runners of the class.
# TYPE runner_scaler_machine_load1 gauge
# HELP runner_scaler_machine_memory_available_bytes Memory available to new processes on the machine that runs the runners of the class, in bytes.
# TYPE runner_scaler_machine_memory_available_bytes gauge
`

func TestTheLoadOfARunningMachineIsReadAtEachScrape(t *testing.T) {
	registry, logs := newRegistry(t)
	machine := &fakeMachine{load: runner.Load{Average: 11.65, AvailableMiB: 6786}, running: true}
	registry.AddMachine("small", machine)
	registry.AddClass("macos", &fakeClass{})
	compare(t, registry, loadHelp+`
runner_scaler_machine_load1{runner_class="small"} 11.65
runner_scaler_machine_memory_available_bytes{runner_class="small"} 7.115636736e+09
`, "runner_scaler_machine_load1", "runner_scaler_machine_memory_available_bytes")
	machine.answer(runner.Load{Average: 0.5, AvailableMiB: 1}, true, nil)
	compare(t, registry, loadHelp+`
runner_scaler_machine_load1{runner_class="small"} 0.5
runner_scaler_machine_memory_available_bytes{runner_class="small"} 1.048576e+06
`, "runner_scaler_machine_load1", "runner_scaler_machine_memory_available_bytes")
	if machine.calls != 2 {
		t.Errorf("load read %d times, want once per scrape", machine.calls)
	}
	if got := len(logs.Records()); got != 0 {
		t.Errorf("%d log records, want none while the reads succeed", got)
	}
}

func TestAMachineThatDoesNotRunGivesNoLoad(t *testing.T) {
	registry, logs := newRegistry(t)
	registry.AddMachine("small", &fakeMachine{load: runner.Load{Average: 1, AvailableMiB: 1}})
	compare(t, registry, "", "runner_scaler_machine_load1", "runner_scaler_machine_memory_available_bytes")
	if got := len(logs.Records()); got != 0 {
		t.Errorf("%d log records, want none for a machine that does not run", got)
	}
}

func TestAFailedLoadReadIsLoggedOnceUntilAReadSucceeds(t *testing.T) {
	registry, logs := newRegistry(t)
	machine := &fakeMachine{err: errors.New("canary-machine unreachable")}
	registry.AddMachine("medium", machine)
	for range 3 {
		compare(t, registry, "", "runner_scaler_machine_load1", "runner_scaler_machine_memory_available_bytes")
	}
	if got := len(logs.Events(logging.EventMachineLoadFailed)); got != 1 {
		t.Fatalf("%d machine.load.failed records after three failed scrapes, want 1", got)
	}
	machine.answer(runner.Load{Average: 2, AvailableMiB: 2}, true, nil)
	compare(t, registry, loadHelp+`
runner_scaler_machine_load1{runner_class="medium"} 2
runner_scaler_machine_memory_available_bytes{runner_class="medium"} 2.097152e+06
`, "runner_scaler_machine_load1", "runner_scaler_machine_memory_available_bytes")
	machine.answer(runner.Load{}, false, errors.New("canary-machine unreachable"))
	compare(t, registry, "", "runner_scaler_machine_load1")
	compare(t, registry, "", "runner_scaler_machine_load1")

	logs.CheckAll(t, "canary-machine")
	failures := logs.Events(logging.EventMachineLoadFailed)
	if len(failures) != 2 {
		t.Fatalf("%d machine.load.failed records, want one per run of failures", len(failures))
	}
	if got := failures[1].Attributes[logging.AttributeClass].String(); got != "medium" {
		t.Errorf("runner.class = %q, want medium", got)
	}
}

func TestAStoppedMachineEndsARunOfFailures(t *testing.T) {
	registry, logs := newRegistry(t)
	machine := &fakeMachine{err: errors.New("unreachable")}
	registry.AddMachine("small", machine)
	compare(t, registry, "", "runner_scaler_machine_load1")
	machine.answer(runner.Load{}, false, nil)
	compare(t, registry, "", "runner_scaler_machine_load1")
	machine.answer(runner.Load{}, false, errors.New("unreachable"))
	compare(t, registry, "", "runner_scaler_machine_load1")
	if got := len(logs.Events(logging.EventMachineLoadFailed)); got != 2 {
		t.Fatalf("%d machine.load.failed records, want 2: a read of a stopped machine succeeds", got)
	}
}

func TestAHungLoadReadEndsAtItsTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry, logs := newRegistry(t)
		machine := &fakeMachine{hung: true}
		registry.AddMachine("small", machine)
		start := time.Now()
		compare(t, registry, "", "runner_scaler_machine_load1")
		if waited := time.Since(start); waited <= 0 || waited > 10*time.Second {
			t.Errorf("the scrape waited %s for a hung machine, want a short timeout", waited)
		}
		if len(machine.deadlines) != 1 || machine.deadlines[0].IsZero() {
			t.Errorf("deadlines = %v, want one read with a deadline", machine.deadlines)
		}
		if got := len(logs.Events(logging.EventMachineLoadFailed)); got != 1 {
			t.Errorf("%d machine.load.failed records, want 1 for a read that timed out", got)
		}
	})
}
