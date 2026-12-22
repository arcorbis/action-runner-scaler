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
