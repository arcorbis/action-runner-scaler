package podman_test

import (
	"context"
	"errors"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
)

const (
	machinePID = 13
	otherPID   = 23
)

// frozenRig is a running machine that does not answer, beside another machine of the host.
func frozenRig(t *testing.T) (*machineRig, *hostProcesses) {
	t.Helper()
	r := newMachineRig(t, podmantest.Running)
	other := "/tmp/podman/other-" + testMachine + "-gvproxy.sock"
	host := &hostProcesses{processes: []podman.Process{
		{PID: 22, Command: proxy + other},
		{PID: otherPID, Command: "/opt/example/bin/krunkit --device virtio-net,unixSocketPath=" + other + ",mac=5a:94:ef:00:00:02"},
		{PID: 12, Command: proxy + live + " -forward-user core"},
		{PID: machinePID, Command: "/opt/example/bin/krunkit --device virtio-net,unixSocketPath=" + live + ",mac=5a:94:ef:00:00:01"},
	}}
	r.machine.Processes = host
	r.commands.SetSilent(true)
	return r, host
}

func (r *machineRig) check(t *testing.T, times int) {
	t.Helper()
	for range times {
		if lost, err := r.machine.RecoverLost(t.Context()); lost || err != nil {
			t.Fatalf("lost %v, error %v, want neither", lost, err)
		}
	}
}

func TestAMachineThatStaysSilentIsKilledAfterFourProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, host := frozenRig(t)
		r.run(t, "runner")
		began := time.Now()
		r.check(t, 3)
		if len(host.killed) != 0 {
			t.Fatalf("killed %v after three probes", host.killed)
		}
		r.check(t, 1)
		if !slices.Equal(host.killed, []int{machinePID}) {
			t.Fatalf("killed %v, want the machine only", host.killed)
		}
		if got := time.Since(began); got != 2*time.Minute {
			t.Errorf("the four probes took %v, want 2m", got)
		}
		record := r.checkMachineEvent(t, "machine.frozen")
		if got := record.Attributes["runner.busy.count"].Int64(); got != 1 {
			t.Errorf("runner.busy.count = %d, want 1", got)
		}
	})
}

func TestAKilledMachineStartsAgainAtTheNextCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := frozenRig(t)
		r.run(t, "runner")
		r.check(t, 4)
		r.commands.SetState(podmantest.Stopped)
		r.commands.SetSilent(false)
		lost, err := r.machine.RecoverLost(t.Context())
		if !lost || err != nil || r.commands.CurrentState() != podmantest.Running {
			t.Fatalf("lost %v, error %v, state %s", lost, err, r.commands.CurrentState())
		}
	})
}

func TestAnIdleFrozenMachineIsKilledToo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, host := frozenRig(t)
		r.check(t, 4)
		if !slices.Equal(host.killed, []int{machinePID}) {
			t.Fatalf("killed %v, want the machine", host.killed)
		}
	})
}

func TestAnAnswerStartsTheCountAgain(t *testing.T) {
	for name, answer := range map[string]error{"containers": nil, "an error": errors.New("refused")} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, host := frozenRig(t)
				r.check(t, 3)
				r.commands.SetSilent(false)
				r.commands.PSErr = answer
				r.check(t, 1)
				r.commands.SetSilent(true)
				r.check(t, 3)
				if len(host.killed) != 0 {
					t.Fatalf("killed %v, want none", host.killed)
				}
			})
		})
	}
}

func TestTheEndOfTheScalerIsNotAFrozenMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, host := frozenRig(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		for range 4 {
			if _, err := r.machine.RecoverLost(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if len(host.killed) != 0 {
			t.Fatalf("killed %v, want none", host.killed)
		}
	})
}

func TestAFailedKillIsReturned(t *testing.T) {
	refused := errors.New("refused")
	for name, test := range map[string]struct {
		change func(*machineRig, *hostProcesses)
		fails  bool
	}{
		"refused":          {func(_ *machineRig, h *hostProcesses) { h.killErr = refused }, true},
		"already gone":     {func(_ *machineRig, h *hostProcesses) { h.killErr = syscall.ESRCH }, false},
		"no list":          {func(_ *machineRig, h *hostProcesses) { h.listErr = refused }, true},
		"no process found": {func(_ *machineRig, h *hostProcesses) { h.processes = h.processes[:3] }, true},
		"no processes":     {func(r *machineRig, _ *hostProcesses) { r.machine.Processes = nil }, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, host := frozenRig(t)
				test.change(r, host)
				r.check(t, 3)
				if _, err := r.machine.RecoverLost(t.Context()); (err != nil) != test.fails {
					t.Fatalf("error %v, want one: %v", err, test.fails)
				}
			})
		})
	}
}

func TestTheIdleStopDoesNotWaitForAFrozenMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := frozenRig(t)
		if _, err := r.machine.List(t.Context(), "small"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idleDelay + time.Minute)
		synctest.Wait()
		if r.commands.Count(stopCall) != 0 {
			t.Fatal("a machine whose containers are unknown was stopped")
		}
		r.checkMachineEvent(t, "machine.list.failed")
	})
}
