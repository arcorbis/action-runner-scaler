package metrics_test

import (
	"sync"
	"testing"
)

// fakeClass is the state of a class, as its scaler reports it.
type fakeClass struct {
	mu              sync.Mutex
	available, busy int
	paused          bool
}

func (c *fakeClass) Runners() (available, busy int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.available, c.busy
}

func (c *fakeClass) Paused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused
}

func (c *fakeClass) set(available, busy int, paused bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.available, c.busy, c.paused = available, busy, paused
}

func TestTheRunnersAndThePauseOfAClassAreReadAtEachScrape(t *testing.T) {
	registry := newRegistry(t)
	small := &fakeClass{}
	small.set(2, 1, false)
	registry.AddClass("small", small)
	compare(t, registry, `
# HELP cicd_worker_count Number of runners of the class, by state: available waits for a job, busy runs one.
# TYPE cicd_worker_count gauge
cicd_worker_count{cicd_worker_state="available",runner_class="small"} 2
cicd_worker_count{cicd_worker_state="busy",runner_class="small"} 1
# HELP runner_scaler_class_paused 1 while the class is paused after repeated early exits, 0 otherwise.
# TYPE runner_scaler_class_paused gauge
runner_scaler_class_paused{runner_class="small"} 0
`, "cicd_worker_count", "runner_scaler_class_paused")

	small.set(0, 3, true)
	compare(t, registry, `
# HELP cicd_worker_count Number of runners of the class, by state: available waits for a job, busy runs one.
# TYPE cicd_worker_count gauge
cicd_worker_count{cicd_worker_state="available",runner_class="small"} 0
cicd_worker_count{cicd_worker_state="busy",runner_class="small"} 3
# HELP runner_scaler_class_paused 1 while the class is paused after repeated early exits, 0 otherwise.
# TYPE runner_scaler_class_paused gauge
runner_scaler_class_paused{runner_class="small"} 1
`, "cicd_worker_count", "runner_scaler_class_paused")
}
