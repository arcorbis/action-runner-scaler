package cli

import (
	"context"
	"errors"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"log/slog"
	"testing"
	"time"
)

type recoveryClassFake struct{ available, busy, stopped, ended int }

func (f *recoveryClassFake) Runners() (int, int)               { return f.available, f.busy }
func (f *recoveryClassFake) EndRecovery(context.Context) error { f.ended++; return nil }
func (f *recoveryClassFake) StopForResume(context.Context) error {
	f.stopped++
	f.available = 0
	return nil
}

type recoveryMachineFake struct {
	lag        time.Duration
	restarts   int
	lost       bool
	restartErr error
}

func (f *recoveryMachineFake) ClockLag(context.Context, time.Time) (time.Duration, error) {
	return f.lag, nil
}
func (f *recoveryMachineFake) RecoverLost(context.Context) (bool, error) { return f.lost, nil }
func (f *recoveryMachineFake) Restart(context.Context) error             { f.restarts++; return f.restartErr }
func TestRecoveryWaitsForBusyRunners(t *testing.T) {
	c := &recoveryClassFake{available: 1, busy: 1}
	m := &recoveryMachineFake{lag: 11 * time.Minute}
	r := recovery{classes: []registeredClass{{class: c, machine: true}}, machine: m, logger: slog.New(slog.DiscardHandler)}
	if err := r.resume(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.stopped != 2 || m.restarts != 0 {
		t.Fatalf("stops %d restarts %d", c.stopped, m.restarts)
	}
	c.busy = 0
	if err := r.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.restarts != 1 {
		t.Fatalf("restarts %d", m.restarts)
	}
}

func TestRecoveryLeavesBusyRunnersWhenClockIsCorrect(t *testing.T) {
	c := &recoveryClassFake{available: 1, busy: 1}
	m := &recoveryMachineFake{lag: 30 * time.Second}
	r := recovery{classes: []registeredClass{{class: c, machine: true}}, machine: m, logger: slog.New(slog.DiscardHandler)}
	if err := r.resume(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.active || m.restarts != 0 {
		t.Fatalf("active %v, restarts %d", r.active, m.restarts)
	}
}

func TestLostMachineLog(t *testing.T) {
	logs := loggingtest.New()
	c := &recoveryClassFake{busy: 2}
	m := &recoveryMachineFake{lost: true}
	r := recovery{classes: []registeredClass{{class: c, machine: true}}, machine: m, machineName: "invented-machine", logger: logs.Logger()}
	if err := r.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	records := logs.Events("machine.lost")
	if len(records) != 1 || records[0].Attributes["runner.busy.count"].Int64() != 2 {
		t.Fatalf("records %v", records)
	}
	logs.CheckAll(t)
}

func TestRecoveryLogsSkewAndRestart(t *testing.T) {
	logs := loggingtest.New()
	c := &recoveryClassFake{available: 1}
	m := &recoveryMachineFake{lag: 11 * time.Minute}
	r := recovery{classes: []registeredClass{{class: c, machine: true}}, machine: m, logger: logs.Logger()}
	if err := r.resume(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(logs.Events("machine.clock.skewed")) != 1 || len(logs.Events("machine.restarted")) != 1 {
		t.Fatalf("logs %s", logs)
	}
	logs.CheckAll(t)
}

func TestHostResumedLog(t *testing.T) {
	logs := loggingtest.New()
	c := &recoveryClassFake{available: 1}
	r := recovery{classes: []registeredClass{{class: c}}, logger: logs.Logger()}
	if err := r.hostResumed(context.Background(), time.Now(), 11*time.Minute); err != nil {
		t.Fatal(err)
	}
	records := logs.Events("host.resumed")
	if len(records) != 1 || records[0].Attributes["host.sleep.duration"].Float64() != 660 {
		t.Fatalf("records %v", records)
	}
	if c.stopped != 1 {
		t.Fatalf("stops %d", c.stopped)
	}
	logs.CheckAll(t)
}

func TestForeignContainerDoesNotBlockTartRecovery(t *testing.T) {
	container := &recoveryClassFake{available: 1}
	tart := &recoveryClassFake{available: 1}
	m := &recoveryMachineFake{lag: 11 * time.Minute, restartErr: errors.New("foreign container")}
	r := recovery{classes: []registeredClass{{class: container, machine: true}, {class: tart}}, machine: m, logger: slog.New(slog.DiscardHandler)}
	if err := r.resume(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.poll(context.Background()); err == nil {
		t.Fatal("expected restart failure")
	}
	if tart.ended != 1 || container.ended != 0 {
		t.Fatalf("tart ended %d, container ended %d", tart.ended, container.ended)
	}
}
