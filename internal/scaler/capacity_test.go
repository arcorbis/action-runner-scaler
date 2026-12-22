package scaler_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// capacityRig returns a rig of the small class whose places are an allocator of the capacity, shared with xsmall.
// clock, when set, is the clock of the crash-loop breaker.
func capacityRig(t *testing.T, capacity runner.Capacity, clock *fakeClock) (*rig, *runner.Allocator) {
	t.Helper()
	allocator, err := runner.NewAllocator(runner.AllocatorConfig{Capacity: capacity, Classes: []runner.ClassName{"xsmall", "small"}})
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, 1)
	config := r.config
	config.Places = allocator
	if clock != nil {
		config.Now = clock.Now
	}
	rebuilt, err := scaler.New(config)
	if err != nil {
		t.Fatal(err)
	}
	r.config, r.scaler, r.places = config, rebuilt, allocator
	return r, allocator
}

func TestAScalerReportsItsWaitingJobsToTheAllocator(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, allocator := capacityRig(t, runner.Capacity{CPUs: 3, MemoryGiB: 6}, nil)
		if err := r.scale(t, message(2)); err != nil {
			t.Fatal(err)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1: one small runner fits", got)
		}
		time.Sleep(runner.ReservationDelay + time.Second)
		allocator.Want("xsmall", 1)
		if release, err := allocator.TryAcquire("xsmall"); !errors.Is(err, runner.ErrFull) {
			if err == nil {
				release()
			}
			t.Fatalf("TryAcquire(xsmall) error = %v, want a refusal while the small job waits past the delay", err)
		}
	})
}

func TestAScalerWithdrawsAJobThatNoLongerWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, allocator := capacityRig(t, runner.Capacity{CPUs: 3, MemoryGiB: 6}, nil)
		if err := r.scale(t, message(2)); err != nil {
			t.Fatal(err)
		}
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(runner.ReservationDelay + time.Second)
		allocator.Want("xsmall", 1)
		release, err := allocator.TryAcquire("xsmall")
		if err != nil {
			t.Fatalf("TryAcquire(xsmall): %v, want a runner: no small job waits", err)
		}
		release()
	})
}

func TestAPausedClassReportsNoWaitingJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
		r, allocator := capacityRig(t, runner.Capacity{CPUs: 8, MemoryGiB: 16}, clock)
		r.startRunners(t, 3)
		r.exit(0, 1, 2)
		if r.pauseCount() != 1 {
			t.Fatalf("pauses = %d, want 1", r.pauseCount())
		}
		if err := r.scale(t, message(4)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(runner.ReservationDelay + time.Second)
		allocator.Want("xsmall", 1)
		release, err := allocator.TryAcquire("xsmall")
		if err != nil {
			t.Fatalf("TryAcquire(xsmall): %v, want a runner: a paused class holds nothing back", err)
		}
		release()
	})
}

func TestWakeStartsAWaitingJobOnceResourcesAreFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := capacityRig(t, runner.Capacity{CPUs: 2, MemoryGiB: 4}, nil)
		if err := r.scale(t, message(2)); err != nil {
			t.Fatal(err)
		}
		r.runtime.Exit(0)
		synctest.Wait()
		if got := r.scaler.Running(); got != 0 {
			t.Fatalf("Running = %d after the exit, want 0", got)
		}
		if err := r.scaler.Wake(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d after Wake, want 1", got)
		}
	})
}

func TestWakeDoesNothingWhileTheHostRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := capacityRig(t, runner.Capacity{CPUs: 2, MemoryGiB: 4}, nil)
		if err := r.scaler.StopForResume(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		if err := r.scaler.Wake(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 0 {
			t.Fatalf("Running = %d after Wake during a recovery, want 0", got)
		}
		if err := r.scaler.EndRecovery(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d after the recovery, want 1", got)
		}
	})
}

func TestWakeReturnsTheFailureOfAStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := capacityRig(t, runner.Capacity{CPUs: 2, MemoryGiB: 4}, nil)
		sentinelErr := errors.New("run failed")
		r.runtime.Fail = func(runner.Request) error { return sentinelErr }
		if err := r.scale(t, message(1)); !errors.Is(err, sentinelErr) {
			t.Fatalf("Scale error = %v, want the failure of the start", err)
		}
		if err := r.scaler.Wake(context.Background()); !errors.Is(err, sentinelErr) {
			t.Fatalf("Wake error = %v, want the failure of the start", err)
		}
	})
}

func TestWakeStartsNoRunnerForAJobThatEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := capacityRig(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, nil)
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		name := r.runnerName(t, 0)
		if err := r.scale(t, scaler.Message{JobsStarted: []scaler.Job{{Runner: name}}}); err != nil {
			t.Fatal(err)
		}
		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.Wake(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("%d runners started after the exit of the busy runner and a wake, want 1", got)
		}
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Requests()); got != 2 {
			t.Fatalf("%d runners started after a message assigns a new job, want 2", got)
		}
	})
}

// GitHub reports a job completed, with the count of the jobs left, before the container of its runner exits.
func TestAQueuedJobStartsOnceTheRunnerOfACompletedJobExits(t *testing.T) {
	left := 1
	cases := []struct {
		name     string
		messages func(finished string) []scaler.Message
	}{
		{"the completion holds the count", func(finished string) []scaler.Message {
			return []scaler.Message{{JobsCompleted: []scaler.Job{{Runner: finished}}, Assigned: &left}}
		}},
		{"the count follows the completion", func(finished string) []scaler.Message {
			return []scaler.Message{{JobsCompleted: []scaler.Job{{Runner: finished}}}, {Assigned: &left}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _ := capacityRig(t, runner.Capacity{CPUs: 2, MemoryGiB: 4}, nil)
				if err := r.scale(t, message(2)); err != nil {
					t.Fatal(err)
				}
				finished := r.runnerName(t, 0)
				if err := r.scale(t, scaler.Message{JobsStarted: []scaler.Job{{Runner: finished}}}); err != nil {
					t.Fatal(err)
				}
				for _, message := range tc.messages(finished) {
					if err := r.scale(t, message); err != nil {
						t.Fatal(err)
					}
				}
				r.runtime.Exit(0)
				synctest.Wait()
				if err := r.scaler.Wake(context.Background()); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if got := len(r.runtime.Requests()); got != 2 {
					t.Fatalf("%d runners started, want 2: the count holds the queued job only", got)
				}
			})
		})
	}
}

// A completion without a count leaves the finished job in the last count, so its exit still takes it out.
func TestTheExitOfACompletedJobOutsideTheCountStartsNoRunner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := capacityRig(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, nil)
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		finished := r.runnerName(t, 0)
		if err := r.scale(t, scaler.Message{JobsStarted: []scaler.Job{{Runner: finished}}}); err != nil {
			t.Fatal(err)
		}
		if err := r.scale(t, scaler.Message{JobsCompleted: []scaler.Job{{Runner: finished}}}); err != nil {
			t.Fatal(err)
		}
		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.Wake(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("%d runners started, want 1: the only job is done", got)
		}
	})
}

// The completion of a job that ended during a restart may reach no session, so the count of the new session may
// leave it out already.
func TestTheExitOfAnAdoptedRunnerTakesNoJobOutOfTheCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _ := capacityRig(t, runner.Capacity{CPUs: 2, MemoryGiB: 4}, nil)
		r.runtime.Leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		r.runtime.ExitName(leftoverA)
		synctest.Wait()
		if err := r.scaler.Wake(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("%d runners started after the exit of the adopted runner, want 1 for the job assigned", got)
		}
	})
}

func TestAWakeStopsAnIdleRunnerLeftOverByAJobThatEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.startRunners(t, 3)
		busy := r.runnerName(t, 0)
		if err := r.scale(t, scaler.Message{JobsStarted: []scaler.Job{{Runner: busy}}, Assigned: new(2)}); err != nil {
			t.Fatal(err)
		}
		r.runtime.Exit(0)
		synctest.Wait()
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scaler.Wake(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Stopped()); got != 1 {
			t.Fatalf("%d idle runners stopped, want 1: two jobs were assigned and one of them ended", got)
		}
	})
}

// wakingPlaces wakes the scaler at each release, as the allocator does, but at once and in the releasing goroutine.
type wakingPlaces struct {
	scaler.Places
	wake func()
}

func (p *wakingPlaces) TryAcquire(class runner.ClassName) (func(), error) {
	release, err := p.Places.TryAcquire(class)
	if err != nil {
		return nil, err
	}
	return func() {
		release()
		p.wake()
	}, nil
}

func TestTheExitThatPausesTheClassStartsNoRunnerThroughItsRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 6)
		places := &wakingPlaces{Places: r.places}
		config := r.config
		config.Places = places
		config.Now = (&fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}).Now
		rebuilt, err := scaler.New(config)
		if err != nil {
			t.Fatal(err)
		}
		r.config, r.scaler = config, rebuilt
		places.wake = func() {
			if err := rebuilt.Wake(context.Background()); err != nil {
				t.Error(err)
			}
		}
		r.startRunners(t, 3)
		r.exit(0)
		r.exit(1)
		if got := len(r.runtime.Requests()); got != 5 {
			t.Fatalf("%d runners started after two early exits, want 5: each release starts a runner again", got)
		}
		r.exit(2)
		if r.pauseCount() != 1 {
			t.Fatalf("pauses = %d, want 1", r.pauseCount())
		}
		if got := len(r.runtime.Requests()); got != 5 {
			t.Fatalf("%d runners started after the third early exit, want 5: the pause holds back the start", got)
		}
	})
}
