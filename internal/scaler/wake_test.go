package scaler_test

import (
	"context"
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
