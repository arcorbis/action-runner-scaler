package scaler_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// fakeMachine answers each Load with its fields and counts the calls.
type fakeMachine struct {
	load    runner.Load
	running bool
	err     error
	calls   int
}

func (m *fakeMachine) Load(context.Context) (runner.Load, bool, error) {
	m.calls++
	return m.load, m.running, m.err
}

// newSummaryRig returns a rig of the small class with three places whose summaries read machine.
func newSummaryRig(t *testing.T, machine scaler.Machine) *rig {
	t.Helper()
	r := newRig(t, 3)
	r.config.Machine = machine
	var err error
	r.scaler, err = scaler.New(r.config)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// summarize runs Summarize until the end of the test.
func (r *rig) summarize(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.scaler.Summarize(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// poll hands the message to the scaler.
func (r *rig) poll(t *testing.T, m scaler.Message) {
	t.Helper()
	if err := r.scaler.Scale(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

func TestASummaryAfterTheIntervalCountsThePollsTheJobsAndTheRunners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newSummaryRig(t, nil)
		r.summarize(t)
		r.poll(t, scaler.Message{Assigned: new(3), JobsAssigned: []scaler.Job{ciJob, ciJob}})
		r.poll(t, scaler.Message{JobsStarted: []scaler.Job{{Runner: r.runnerName(t, 0)}}})
		for range 8 {
			r.poll(t, scaler.Message{})
		}
		time.Sleep(scaler.SummaryInterval - time.Second)
		synctest.Wait()
		if got := r.logs.Events("scaleset.summary"); len(got) != 0 {
			t.Fatalf("%d summaries before the interval, want none", len(got))
		}
		time.Sleep(time.Second)
		synctest.Wait()

		r.logs.CheckAll(t, testHost)
		summary := onlyEvent(t, r.logs, "scaleset.summary")
		checkLevel(t, summary.Level, slog.LevelInfo)
		checkAttributes(t, summary, map[string]any{
			"runner.class": "small", "runner.idle.count": int64(2), "runner.busy.count": int64(1), "scaleset.poll.count": int64(10),
			"job.assigned.count": int64(2), "job.started.count": int64(1), "job.completed.count": int64(0),
		})
		for _, key := range []string{"system.cpu.load_average.1m", "system.memory.available_mib"} {
			if _, ok := summary.Attributes[key]; ok {
				t.Errorf("the summary carries %s, want none without a machine", key)
			}
		}
	})
}

func TestTheNextSummaryCountsOnlyItsOwnPeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newSummaryRig(t, nil)
		r.summarize(t)
		r.poll(t, scaler.Message{JobsAssigned: []scaler.Job{ciJob}})
		time.Sleep(scaler.SummaryInterval)
		synctest.Wait()
		r.poll(t, scaler.Message{JobsCompleted: []scaler.Job{{Result: scaler.ResultSuccess}}})
		time.Sleep(scaler.SummaryInterval)
		synctest.Wait()

		summaries := r.logs.Events("scaleset.summary")
		if len(summaries) != 2 {
			t.Fatalf("%d summaries, want 2", len(summaries))
		}
		checkAttributes(t, summaries[1], map[string]any{"scaleset.poll.count": int64(1), "job.assigned.count": int64(0), "job.completed.count": int64(1)})
	})
}

func TestASummaryCarriesTheLoadOfARunningMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		machine := &fakeMachine{load: runner.Load{Average: 11.65, AvailableMiB: 6786}, running: true}
		r := newSummaryRig(t, machine)
		r.summarize(t)
		time.Sleep(scaler.SummaryInterval)
		synctest.Wait()

		r.logs.CheckAll(t, testHost)
		checkAttributes(t, onlyEvent(t, r.logs, "scaleset.summary"), map[string]any{"system.cpu.load_average.1m": 11.65, "system.memory.available_mib": int64(6786)})
		if machine.calls != 1 {
			t.Errorf("load read %d times, want once per summary", machine.calls)
		}
	})
}

func TestASummaryOfAStoppedMachineCarriesNoLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newSummaryRig(t, &fakeMachine{load: runner.Load{Average: 1, AvailableMiB: 1}})
		r.summarize(t)
		time.Sleep(scaler.SummaryInterval)
		synctest.Wait()

		if _, ok := onlyEvent(t, r.logs, "scaleset.summary").Attributes["system.cpu.load_average.1m"]; ok {
			t.Error("the summary carries a load, want none while the machine is stopped")
		}
	})
}

func TestALoadNotReadIsAWarningAndTheSummaryStillComes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newSummaryRig(t, &fakeMachine{err: errors.New("ssh refused")})
		r.summarize(t)
		time.Sleep(scaler.SummaryInterval)
		synctest.Wait()

		r.logs.CheckAll(t, testHost)
		failed := onlyEvent(t, r.logs, "machine.load.failed")
		checkLevel(t, failed.Level, slog.LevelWarn)
		checkAttributes(t, failed, map[string]any{"runner.class": "small"})
		onlyEvent(t, r.logs, "scaleset.summary")
	})
}
