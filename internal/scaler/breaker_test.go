package scaler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const pausedMessage = "class paused after repeated early exits"

// fakeClock is the clock of the crash-loop breaker.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeRepairer records the podman commands of a repair and fails the ones listed in errs, keyed by the joined arguments.
type fakeRepairer struct {
	mu    sync.Mutex
	calls [][]string
	errs  map[string]error
}

func (f *fakeRepairer) Output(_ context.Context, arguments ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(arguments))
	return "", f.errs[strings.Join(arguments, " ")]
}

func (f *fakeRepairer) Calls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

var repairCommands = [][]string{{"system", "check", "--repair"}, {"pull", testImage}}

// breakerRig returns a rig whose scaler uses a fake clock and a fake repairer.
func breakerRig(t *testing.T, places int) (*rig, *fakeClock, *fakeRepairer) {
	t.Helper()
	r := newRig(t, places)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	repairer := &fakeRepairer{}
	config := r.scaler.config
	config.Now = clock.Now
	config.Repairer = repairer
	scaler, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	r.scaler = scaler
	return r, clock, repairer
}

// exit ends the containers of the nth runs, none of which took a job.
func (r *rig) exit(runs ...int) {
	for _, n := range runs {
		r.runtime.Exit(n)
	}
	synctest.Wait()
}

func (r *rig) pauseCount() int {
	return strings.Count(r.logs.String(), pausedMessage)
}

func (r *rig) lastPause(t *testing.T) string {
	t.Helper()
	var last string
	for _, line := range strings.Split(r.logs.String(), "\n") {
		if strings.Contains(line, pausedMessage) {
			last = line
		}
	}
	if last == "" {
		t.Fatal("no pause logged")
	}
	return last
}

func TestThreeEarlyExitsPauseTheClassAndRepairTheRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, clock, repairer := breakerRig(t, 6)
		r.startRunners(t, 3)
		r.exit(0, 1)
		if r.pauseCount() != 0 || len(repairer.Calls()) != 0 {
			t.Fatalf("two early exits paused the class: %s", r.logs.String())
		}
		r.exit(2)

		if got := repairer.Calls(); !slices.EqualFunc(got, repairCommands, slices.Equal) {
			t.Fatalf("repair commands = %v, want %v", got, repairCommands)
		}
		line := r.lastPause(t)
		for _, want := range []string{"level=ERROR", "class=small", "count=3", "pause=1m0s"} {
			if !strings.Contains(line, want) {
				t.Errorf("pause record %q lacks %q", line, want)
			}
		}

		if err := r.scale(t, message(3)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Invocations()); got != 3 {
			t.Fatalf("%d runs while paused, want 3", got)
		}
		clock.Advance(time.Minute)
		if err := r.scale(t, message(3)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Invocations()); got != 6 {
			t.Fatalf("%d runs after the pause, want 6", got)
		}
	})
}

func TestARunnerThatTookAJobResetsTheCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, repairer := breakerRig(t, 8)
		r.startRunners(t, 5)
		r.exit(0, 1)
		if err := r.scale(t, started(5, r.runnerName(t, 2))); err != nil {
			t.Fatal(err)
		}
		r.exit(3, 4)
		if r.pauseCount() != 0 || len(repairer.Calls()) != 0 {
			t.Fatalf("early exits after a job paused the class: %s", r.logs.String())
		}
		if err := r.scale(t, message(5)); err != nil {
			t.Fatal(err)
		}
		runs := len(r.runtime.Invocations())
		if runs <= 5 {
			t.Fatalf("%d runs, want the class to keep starting runners", runs)
		}
		r.exit(5)
		if r.pauseCount() != 1 {
			t.Fatalf("pauses = %d, want 1 after a third early exit since the job", r.pauseCount())
		}
	})
}

func TestARunnerThatExitsAfterItsJobIsNotAnEarlyExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, repairer := breakerRig(t, 8)
		r.startRunners(t, 4)
		for n := range 4 {
			if err := r.scale(t, started(4, r.runnerName(t, n))); err != nil {
				t.Fatal(err)
			}
		}
		r.exit(0, 1, 2, 3)
		if r.pauseCount() != 0 || len(repairer.Calls()) != 0 {
			t.Fatalf("exits after a job paused the class: %s", r.logs.String())
		}
	})
}

func TestAnIdleStoppedRunnerIsNotAnEarlyExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, repairer := breakerRig(t, 8)
		r.startRunners(t, 3)
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Stopped()); got != 3 {
			t.Fatalf("%d runners stopped, want 3", got)
		}
		r.exit(0, 1, 2)
		if err := r.scale(t, message(2)); err != nil {
			t.Fatal(err)
		}
		r.exit(3, 4)
		if r.pauseCount() != 0 || len(repairer.Calls()) != 0 {
			t.Fatalf("idle stops counted as early exits: %s", r.logs.String())
		}
	})
}

func TestARunnerEndedByAShutdownIsNotAnEarlyExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, repairer := breakerRig(t, 8)
		ctx, cancel := context.WithCancel(context.Background())
		if err := r.scaler.Scale(ctx, message(3)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		cancel()
		r.exit(0, 1, 2)
		if r.pauseCount() != 0 || len(repairer.Calls()) != 0 {
			t.Fatalf("a shutdown counted as early exits: %s", r.logs.String())
		}
	})
}

// pauseAgain starts runners for the given exits, ends each of them early and returns the index of the next run.
func pauseAgain(t *testing.T, r *rig, from, exits int) int {
	t.Helper()
	if err := r.scale(t, message(exits)); err != nil {
		t.Fatal(err)
	}
	runs := len(r.runtime.Invocations())
	if runs-from != exits {
		t.Fatalf("%d runs started, want %d", runs-from, exits)
	}
	for n := from; n < runs; n++ {
		r.exit(n)
	}
	return runs
}

func TestThePauseDoublesAtEachNewPauseAndStopsAtThirtyMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, clock, repairer := breakerRig(t, 20)
		next := pauseAgain(t, r, 0, 3)
		want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute}
		for i, pause := range want {
			if i > 0 {
				next = pauseAgain(t, r, next, 1)
			}
			if got := r.pauseCount(); got != i+1 {
				t.Fatalf("pauses = %d, want %d", got, i+1)
			}
			if line := r.lastPause(t); !strings.Contains(line, "pause="+pause.String()) {
				t.Fatalf("pause %d: record %q, want pause=%s", i+1, line, pause)
			}
			if got := len(repairer.Calls()); got != 2*(i+1) {
				t.Fatalf("pause %d: %d repair commands, want %d", i+1, got, 2*(i+1))
			}
			clock.Advance(pause - time.Second)
			if err := r.scale(t, message(1)); err != nil {
				t.Fatal(err)
			}
			if got := len(r.runtime.Invocations()); got != next {
				t.Fatalf("pause %d: a runner started before the pause ended", i+1)
			}
			clock.Advance(time.Second)
		}
	})
}

func TestARunnerThatTookAJobResetsTheBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, clock, _ := breakerRig(t, 20)
		next := pauseAgain(t, r, 0, 3)
		clock.Advance(time.Minute)
		next = pauseAgain(t, r, next, 1)
		if line := r.lastPause(t); !strings.Contains(line, "pause=2m0s") {
			t.Fatalf("second pause record %q, want pause=2m0s", line)
		}
		clock.Advance(2 * time.Minute)
		if err := r.scale(t, message(2)); err != nil {
			t.Fatal(err)
		}
		if err := r.scale(t, started(2, r.runnerName(t, next))); err != nil {
			t.Fatal(err)
		}
		r.exit(next + 1)
		if err := r.scale(t, message(4)); err != nil {
			t.Fatal(err)
		}
		r.exit(next+2, next+3)
		if r.pauseCount() != 3 {
			t.Fatalf("pauses = %d, want 3", r.pauseCount())
		}
		if line := r.lastPause(t); !strings.Contains(line, "pause=1m0s") {
			t.Fatalf("pause after a job: %q, want pause=1m0s", line)
		}
	})
}

func TestARepairFailureIsLoggedAndTheScalerContinues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, clock, repairer := breakerRig(t, 8)
		repairer.errs = map[string]error{
			"system check --repair": errors.New("storage is broken"),
			"pull " + testImage:     errors.New("registry is down"),
		}
		r.startRunners(t, 3)
		r.exit(0, 1, 2)
		if got := repairer.Calls(); !slices.EqualFunc(got, repairCommands, slices.Equal) {
			t.Fatalf("repair commands = %v, want both to run after a failure", got)
		}
		logs := r.logs.String()
		for _, want := range []string{"storage is broken", "registry is down"} {
			if !strings.Contains(logs, want) {
				t.Errorf("logs lack %q: %s", want, logs)
			}
		}
		for _, line := range strings.Split(logs, "\n") {
			if strings.Contains(line, "is broken") || strings.Contains(line, "is down") {
				if !strings.Contains(line, "level=WARN") && !strings.Contains(line, "level=ERROR") {
					t.Errorf("repair failure logged below WARN: %q", line)
				}
			}
		}
		clock.Advance(time.Minute)
		if err := r.scale(t, message(3)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Invocations()); got != 6 {
			t.Fatalf("%d runs after the pause, want 6", got)
		}
	})
}

func TestARepairThatSucceedsIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, _ := breakerRig(t, 8)
		r.startRunners(t, 3)
		r.exit(0, 1, 2)
		logs := r.logs.String()
		for _, want := range []string{"podman system check --repair", "podman pull"} {
			if !strings.Contains(logs, want) {
				t.Errorf("logs lack %q: %s", want, logs)
			}
		}
	})
}

func TestAPausedClassStartsNothingAndReportsNoError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, clock, _ := breakerRig(t, 4)
		r.startRunners(t, 3)
		r.exit(0, 1, 2)
		names := len(r.configs.Names())
		free := r.free(t)

		started, err := r.scaler.start(context.Background())
		if started || err != nil {
			t.Fatalf("start = %v, %v, want false and no error while paused", started, err)
		}
		if got := len(r.configs.Names()); got != names {
			t.Errorf("a JIT configuration was issued while paused")
		}
		if got := r.free(t); got != free {
			t.Errorf("free places = %d, want %d", got, free)
		}

		clock.Advance(time.Minute)
		started, err = r.scaler.start(context.Background())
		if !started || err != nil {
			t.Fatalf("start = %v, %v, want true after the pause", started, err)
		}
	})
}

func TestAPauseWithoutARepairerStillPauses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 4)
		r.startRunners(t, 3)
		r.exit(0, 1, 2)
		if r.pauseCount() != 1 {
			t.Fatalf("pauses = %d, want 1", r.pauseCount())
		}
	})
}

func TestExitsDuringAPauseDoNotStartANewPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, repairer := breakerRig(t, 8)
		r.startRunners(t, 5)
		r.exit(0, 1, 2, 3, 4)
		if r.pauseCount() != 1 {
			t.Fatalf("pauses = %d, want 1", r.pauseCount())
		}
		if got := len(repairer.Calls()); got != 2 {
			t.Fatalf("%d repair commands, want 2", got)
		}
		if line := r.lastPause(t); !strings.Contains(line, "pause=1m0s") {
			t.Fatalf("pause record %q, want pause=1m0s", line)
		}
	})
}
