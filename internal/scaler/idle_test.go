package scaler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/actions/scaleset"
)

// started returns a message that reports the start of a job on each named runner.
func started(assigned int, names ...string) *scaleset.RunnerScaleSetMessage {
	m := message(assigned)
	for _, name := range names {
		m.JobStartedMessages = append(m.JobStartedMessages, &scaleset.JobStarted{RunnerName: name})
	}
	return m
}

// runnerName returns the name of the nth runner started.
func (r *rig) runnerName(t *testing.T, n int) string {
	t.Helper()
	runs := r.runtime.Invocations()
	if n >= len(runs) {
		t.Fatalf("%d runs, want a run %d", len(runs), n)
	}
	return argumentAfter(t, runs[n].Arguments, "--name")
}

// startRunners starts n runners from one message.
func (r *rig) startRunners(t *testing.T, n int) {
	t.Helper()
	if err := r.scaler.Scale(context.Background(), message(n)); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	if got := r.scaler.Running(); got != n {
		t.Fatalf("Running = %d, want %d", got, n)
	}
}

func (r *rig) scale(t *testing.T, m *scaleset.RunnerScaleSetMessage) error {
	t.Helper()
	err := r.scaler.Scale(context.Background(), m)
	synctest.Wait()
	return err
}

func TestAnIdleRunnerPastTheDelayWithNoJobIsStoppedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		name := r.runnerName(t, 0)

		time.Sleep(testIdleDelay + time.Second)
		for range 3 {
			if err := r.scale(t, message(0)); err != nil {
				t.Fatal(err)
			}
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{name}) {
			t.Fatalf("Stop calls = %v, want [%s] once", got, name)
		}
		logs := r.logs.String()
		want := `level=INFO msg="runner stopped as idle" name=` + name + ` class=small idle=1m1s`
		if !strings.Contains(logs, want) {
			t.Fatalf("logs lack %q:\n%s", want, logs)
		}
	})
}

func TestAStoppedIdleRunnerKeepsItsPlaceUntilItExits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d after Stop, want 1", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d after Stop, want 1", got)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if got := r.scaler.Running(); got != 0 {
			t.Fatalf("Running = %d after the exit, want 0", got)
		}
		if got := r.free(t); got != 2 {
			t.Fatalf("Free = %d after the exit, want 2", got)
		}
	})
}

func TestAnIdleRunnerIsKeptWhenTheDesiredCountEqualsRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none", got)
		}
	})
}

func TestABusyRunnerPastTheDelayIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		name := r.runnerName(t, 0)
		if err := r.scale(t, started(1, name)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(testIdleDelay * 10)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none for a busy runner", got)
		}
	})
}

func TestAnIdleRunnerUnderTheDelayIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		time.Sleep(testIdleDelay - time.Second)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none under the delay", got)
		}
	})
}

func TestAnIdleRunnerAtExactlyTheDelayIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		time.Sleep(testIdleDelay)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none at exactly the delay", got)
		}
		time.Sleep(time.Nanosecond)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Stopped()); got != 1 {
			t.Fatalf("%d Stop calls just past the delay, want 1", got)
		}
	})
}

func TestAJobStartedForAnUnknownNameIsIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		name := r.runnerName(t, 0)
		if err := r.scale(t, started(1, "mac-mini-small-ffffffff")); err != nil {
			t.Fatalf("Scale error for an unknown runner: %v", err)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
		// The unknown name did not mark the known runner busy.
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{name}) {
			t.Fatalf("Stop calls = %v, want [%s]", got, name)
		}
	})
}

func TestANilJobStartedEntryIsIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		m := message(0)
		m.JobStartedMessages = []*scaleset.JobStarted{nil}
		if err := r.scale(t, m); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAStopFailureIsReturnedAndRetriedOnTheNextCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		name := r.runnerName(t, 0)
		boom := errors.New("podman rm failed")
		r.runtime.stopErr = map[string]error{name: boom}
		time.Sleep(testIdleDelay + time.Second)

		err := r.scale(t, message(0))
		if !errors.Is(err, boom) {
			t.Fatalf("Scale error = %v, want one wrapping %v", err, boom)
		}
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("Scale error = %q, want one naming %s", err, name)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}

		delete(r.runtime.stopErr, name)
		if err := r.scale(t, nil); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{name, name}) {
			t.Fatalf("Stop calls = %v, want the failed one retried", got)
		}
		if err := r.scale(t, nil); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Stopped()); got != 2 {
			t.Fatalf("%d Stop calls, want 2: a stopped runner is not stopped again", got)
		}
	})
}

func TestTwoIdleRunnersWithDesiredOneStopsExactlyOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.startRunners(t, 2)
		time.Sleep(testIdleDelay + time.Second)
		for range 2 {
			if err := r.scale(t, message(1)); err != nil {
				t.Fatal(err)
			}
		}
		if got := r.runtime.Stopped(); len(got) != 1 {
			t.Fatalf("Stop calls = %v, want exactly one", got)
		}
	})
}

func TestAStopFailureDoesNotKeepTheOtherSurplusRunnersFromStopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.startRunners(t, 2)
		boom := errors.New("podman rm failed")
		r.runtime.stopErr = map[string]error{r.runnerName(t, 0): boom, r.runnerName(t, 1): boom}
		time.Sleep(testIdleDelay + time.Second)
		err := r.scale(t, message(0))
		if !errors.Is(err, boom) {
			t.Fatalf("Scale error = %v, want one wrapping %v", err, boom)
		}
		if got := len(r.runtime.Stopped()); got != 2 {
			t.Fatalf("%d Stop calls, want both runners tried", got)
		}
	})
}

func TestTheBusyRunnerIsKeptAndTheIdleOneStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.startRunners(t, 2)
		busy, idle := r.runnerName(t, 0), r.runnerName(t, 1)
		if err := r.scale(t, started(2, busy)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{idle}) {
			t.Fatalf("Stop calls = %v, want [%s]", got, idle)
		}
	})
}

func TestARunnerIsIdleFromItsStartNotFromTheLastMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.startRunners(t, 1)
		time.Sleep(testIdleDelay / 2)
		r.startRunners2(t)
		time.Sleep(testIdleDelay/2 + time.Second)
		// The first runner is past the delay, the second is not.
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{r.runnerName(t, 0)}) {
			t.Fatalf("Stop calls = %v, want the older runner", got)
		}
	})
}

// startRunners2 raises the desired count to 2, which starts one more runner.
func (r *rig) startRunners2(t *testing.T) {
	t.Helper()
	if err := r.scale(t, message(2)); err != nil {
		t.Fatal(err)
	}
	if got := r.scaler.Running(); got != 2 {
		t.Fatalf("Running = %d, want 2", got)
	}
}

func TestAnAdoptedRunnerIsTreatedAsBusyAndNeverStoppedAsIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.runtime.leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(testIdleDelay * 10)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none for an adopted runner", got)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
	})
}

func TestARunnerThatExitedIsNotStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.startRunners(t, 1)
		r.runtime.Exit(0)
		synctest.Wait()
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none after the exit", got)
		}
	})
}

func TestTheOldestIdleRunnerIsStoppedFirst(t *testing.T) {
	// The names are random, so ties on the start time are broken by name; run several draws to cover both orders.
	for range 8 {
		synctest.Test(t, func(t *testing.T) {
			r := newRig(t, 3)
			r.startRunners(t, 1)
			time.Sleep(time.Second)
			r.startRunners2(t)
			time.Sleep(testIdleDelay + time.Minute)
			if err := r.scale(t, message(1)); err != nil {
				t.Fatal(err)
			}
			if got := r.runtime.Stopped(); !slices.Equal(got, []string{r.runnerName(t, 0)}) {
				t.Fatalf("Stop calls = %v, want the first runner, started earlier", got)
			}
		})
	}
}
