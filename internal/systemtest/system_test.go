//go:build system

package systemtest

import (
	"slices"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// oneSmall holds one small runner.
var oneSmall = runner.Capacity{CPUs: 2, MemoryGiB: 4}

func TestEachJobOfAQueueGetsARunner(t *testing.T) {
	const jobs = 3
	cases := map[string]func(*testing.T, *host, string){
		"the completion comes before the exit": func(t *testing.T, h *host, name string) { h.finish(t, name) },
		"the exit comes before the completion": func(t *testing.T, h *host, name string) {
			h.exit(t, name)
			h.awaitEvent(t, "runner.exited", name)
			h.service.complete(t, name)
		},
	}
	for name, finish := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHost(t, oneSmall, "small")
			h.serve(t, 1)
			h.service.queue(t, h.name+"-small", jobs)
			for range jobs {
				finish(t, h, h.next(t))
			}
			time.Sleep(settling)
			if got := len(h.logs.events("runner.started")); got != jobs {
				t.Errorf("%d runners started for %d jobs", got, jobs)
			}
		})
	}
}

func TestAJobOfAnotherClassWaitsForTheSharedCapacity(t *testing.T) {
	h := newHost(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, "xsmall", "small", "medium")
	h.serve(t, 3)
	h.service.queue(t, h.name+"-medium", 2)
	medium := h.next(t)

	h.service.queue(t, h.name+"-small", 1)
	time.Sleep(settling)
	if got := h.containers(t); !slices.Equal(got, []string{medium}) {
		t.Fatalf("containers %q run, want only %s: no small runner fits beside it", got, medium)
	}
	h.service.queue(t, h.name+"-xsmall", 1)
	xsmall := h.next(t)
	if got := h.containers(t); len(got) != 2 || !slices.Contains(got, medium) || !slices.Contains(got, xsmall) {
		t.Fatalf("containers %q run, want %s and %s", got, medium, xsmall)
	}

	h.finish(t, xsmall)
	h.finish(t, medium)
	h.finish(t, h.next(t))
	h.finish(t, h.next(t))
}

func TestAStartRemovesTheContainersThatRunNothing(t *testing.T) {
	h := newHost(t, oneSmall, "small")
	h.expected = []string{"runner.dead.removed"}
	h.leave(t, "small", "aaaaaaaa", false)
	h.leave(t, "small", "bbbbbbbb", true)
	loseStorage(t, h.leave(t, "small", "cccccccc", false))
	h.serve(t, 1)
	if got := h.containers(t, "--all"); len(got) != 0 {
		t.Errorf("containers %q are left, want none", got)
	}
	if got := len(h.logs.events("runner.dead.removed")); got != 3 {
		t.Errorf("%d removals logged, want 3", got)
	}
	h.service.queue(t, h.name+"-small", 1)
	h.finish(t, h.next(t))
}

func TestARestartKeepsTheJobAndServesTheQueue(t *testing.T) {
	cases := map[string]struct{ whileDown bool }{
		"the job ends after the restart":            {false},
		"the job completes while no scaler listens": {true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHost(t, oneSmall, "small")
			stop := h.serve(t, 1)
			h.service.queue(t, h.name+"-small", 2)
			first := h.next(t)
			stop()
			if got := h.containers(t); !slices.Equal(got, []string{first}) {
				t.Fatalf("containers %q run after the stop, want the busy runner %s", got, first)
			}
			if tc.whileDown {
				h.service.complete(t, first)
			}
			h.serve(t, 1)
			h.awaitEvent(t, "runner.adopted", first)
			if tc.whileDown {
				h.exit(t, first)
			} else {
				h.finish(t, first)
			}
			h.finish(t, h.next(t))
		})
	}
}

func TestKillAllRemovesTheRunningAndTheDeadContainers(t *testing.T) {
	h := newHost(t, oneSmall, "small")
	stop := h.serve(t, 1)
	h.service.queue(t, h.name+"-small", 1)
	h.next(t)
	stop()
	loseStorage(t, h.leave(t, "small", "aaaaaaaa", false))
	stdout, err := h.command(t, "kill-all")
	if err != nil {
		t.Fatalf("kill-all = %v, want nil", err)
	}
	if want := "Stopped 2 runners\n"; stdout != want {
		t.Errorf("kill-all printed %q, want %q", stdout, want)
	}
	if got := h.containers(t, "--all"); len(got) != 0 {
		t.Errorf("containers %q are left, want none", got)
	}
}
