package podman_test

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMachineClockLag(t *testing.T) {
	r := newMachineRig(t, "running")
	r.commands.Clock = "2026-12-19T00:00:00Z\n"
	lag, err := r.machine.ClockLag(context.Background(), time.Date(2026, 12, 19, 0, 11, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if lag != 11*time.Minute {
		t.Fatalf("lag = %v, want 11m", lag)
	}
}

func TestRestartRefusesCountedContainers(t *testing.T) {
	r := newMachineRig(t, "running")
	r.run(t, "runner")
	if err := r.machine.Restart(context.Background()); err == nil {
		t.Fatal("restart with container succeeded")
	}
	if r.commands.Count(stopCall) != 0 {
		t.Fatal("machine stopped with a container")
	}
}

func TestRestartKeepsForeignContainers(t *testing.T) {
	r := newMachineRig(t, "running")
	r.commands.PS = "other-container\n"
	if err := r.machine.Restart(context.Background()); err == nil {
		t.Fatal("restart with foreign container succeeded")
	}
	if r.commands.Count(stopCall) != 0 {
		t.Fatal("machine stopped with a foreign container")
	}
}

func TestLostMachineStartsAgain(t *testing.T) {
	r := newMachineRig(t, "running")
	r.run(t, "runner")
	r.commands.SetState("stopped")
	lost, err := r.machine.RecoverLost(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !lost || r.commands.CurrentState() != "running" {
		t.Fatalf("lost %v, state %s", lost, r.commands.CurrentState())
	}
}

func TestRestartMachineWithoutContainers(t *testing.T) {
	r := newMachineRig(t, "running")
	if err := r.machine.Restart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.commands.Count(stopCall) != 1 || r.commands.Count(startCall) != 1 {
		t.Fatalf("calls %v", r.commands.Calls())
	}
}

func TestRestartRetriesStartAfterFailure(t *testing.T) {
	r := newMachineRig(t, "running")
	r.commands.StartErr = errors.New("start failed")
	if err := r.machine.Restart(context.Background()); err == nil {
		t.Fatal("restart unexpectedly succeeded")
	}
	r.commands.StartErr = nil
	if err := r.machine.Restart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.commands.CurrentState() != "running" || r.commands.Count(stopCall) != 1 {
		t.Fatalf("machine state %s, calls %v", r.commands.CurrentState(), r.commands.Calls())
	}
}

func TestStoppedMachineClockDoesNotStartIt(t *testing.T) {
	r := newMachineRig(t, "stopped")
	lag, err := r.machine.ClockLag(context.Background(), time.Now())
	if err != nil || lag != 0 || r.commands.Count(startCall) != 0 {
		t.Fatalf("lag %v error %v calls %v", lag, err, r.commands.Calls())
	}
}
func TestLostMachineIgnoresTransientState(t *testing.T) {
	r := newMachineRig(t, "running")
	r.run(t, "runner")
	r.commands.SetState("starting")
	lost, err := r.machine.RecoverLost(context.Background())
	if err != nil || lost || r.commands.Count(startCall) != 0 {
		t.Fatalf("lost %v error %v calls %v", lost, err, r.commands.Calls())
	}
}
