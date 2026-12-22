package scaler_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

func TestResumeStopsIdleButKeepsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 2)
		idle, busy := r.runnerName(t, 0), r.runnerName(t, 1)
		if err := r.scale(t, started(2, busy)); err != nil {
			t.Fatal(err)
		}
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{idle}) {
			t.Fatalf("stopped %v, want [%s]", got, idle)
		}
	})
}

func TestResumeDefersNewRunners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := r.scale(t, message(2)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("started %d runners during recovery", got)
		}
	})
}

func TestRecoveryStartsDesiredRunners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.EndRecovery(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Requests()); got != 2 {
			t.Fatalf("started %d runners, want 2", got)
		}
	})
}

func TestResumeLogsStopReason(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.startRunners(t, 1)
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		record := onlyEvent(t, r.logs, "runner.stopped")
		if got := record.Attributes["runner.stop.reason"].String(); got != "host_resumed" {
			t.Fatalf("reason %q", got)
		}
		r.logs.CheckAll(t)
	})
}

func TestResumeKeepsARunnerThatGitHubReportsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 2)
		assigned, idle := r.runnerName(t, 0), r.runnerName(t, 1)
		r.registrations.Busy = []string{assigned}
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{idle}) {
			t.Fatalf("stopped %v, want only [%s]", got, idle)
		}
		if got := r.registrations.Removed(); !slices.Contains(got, assigned) {
			t.Fatalf("Remove calls %v, want a deregistration attempt for %s", got, assigned)
		}
	})
}

func TestResumeStopsAnIdleRunnerThatGitHubNoLongerHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.startRunners(t, 1)
		name := r.runnerName(t, 0)
		r.registrations.Unregistered = true
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{name}) {
			t.Fatalf("stopped %v, want [%s]", got, name)
		}
	})
}

func TestResumeKeepsARunnerWhenTheDeregistrationFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.startRunners(t, 1)
		r.registrations.RemoveErr = errors.New("api down")
		if err := r.scaler.StopForResume(context.Background()); err == nil {
			t.Fatal("StopForResume reported no failure")
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("stopped %v without a deregistration", got)
		}
	})
}

func TestRunnersStoppedAtResumeAreNotEarlyExits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.startRunners(t, 3)
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		r.runtime.ExitAll()
		synctest.Wait()
		if got := r.logs.Events("runner.class.paused"); len(got) != 0 {
			t.Fatalf("class paused after runners stopped at resume:\n%s", r.logs)
		}
	})
}
