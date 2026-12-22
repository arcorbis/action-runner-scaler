package scaler_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

func TestAdoptRemovesADeadContainerInsteadOfAdoptingIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		r.runtime.Dead = []string{leftoverB}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.runtime.Waited(); !slices.Equal(got, []string{leftoverA}) {
			t.Fatalf("Wait calls = %v, want only the running leftover", got)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{leftoverB}) {
			t.Fatalf("Stop calls = %v, want the dead leftover", got)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
		record := onlyEvent(t, r.logs, "runner.dead.removed")
		checkAttributes(t, record, map[string]any{"runner.id": leftoverB[len(leftoverB)-8:], "runner.class": "small"})
		r.logs.CheckAll(t, leftoverB, testHost)
	})
}

func TestADeadContainerWhoseRemovalFailsIsNotAdopted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.runtime.Leftovers = []string{leftoverA}
		r.runtime.Dead = []string{leftoverA}
		r.runtime.StopErr = map[string]error{leftoverA: errors.New("store cannot resolve it")}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.runtime.Waited(); len(got) != 0 {
			t.Fatalf("Wait calls = %v, want none", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
		onlyEvent(t, r.logs, "runner.stop.failed")
		if got := r.logs.Events("runner.dead.removed"); len(got) != 0 {
			t.Fatalf("dead removal logged after a failure:\n%s", r.logs)
		}
	})
}

func TestAdoptLeavesADeadContainerOfAnotherHostAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		other := "other-host-small-cccccccc"
		r.runtime.Dead = []string{other}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none for another host", got)
		}
	})
}

func TestAnEarlyExitRemovesWhatIsLeftOfItsContainer(t *testing.T) {
	cases := map[string]struct {
		stopErr error
		failed  int
	}{
		"the removal works": {nil, 0},
		"the removal fails": {errors.New("store cannot resolve it"), 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, 2)
				r.startRunners(t, 2)
				early := r.runnerName(t, 0)
				r.runtime.StopErr = map[string]error{early: tc.stopErr}
				r.runtime.Exit(0)
				synctest.Wait()
				if got := r.runtime.Stopped(); !slices.Equal(got, []string{early}) {
					t.Fatalf("Stop calls = %v, want only the runner that exited early, %s", got, early)
				}
				if got := len(r.logs.Events("runner.stop.failed")); got != tc.failed {
					t.Fatalf("%d runner.stop.failed records, want %d:\n%s", got, tc.failed, r.logs)
				}
				r.logs.CheckAll(t)
			})
		})
	}
}
