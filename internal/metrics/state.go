package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Class reports the runners and the pause of one class. *scaler.Scaler satisfies it.
type Class interface {
	// Runners returns the number of counted runners waiting for a job and the number running one.
	Runners() (available, busy int)
	// Paused reports whether the class is paused after repeated early exits.
	Paused() bool
}

// state is the collector of what is read at each scrape: the runners and the pause of each class.
type state struct {
	workers *prometheus.Desc
	paused  *prometheus.Desc

	mu      sync.Mutex
	classes map[runner.ClassName]Class
}

func newState() *state {
	return &state{
		workers: prometheus.NewDesc("cicd_worker_count",
			"Number of runners of the class, by state: available waits for a job, busy runs one.",
			[]string{labelClass, labelWorkerState}, nil),
		paused: prometheus.NewDesc("runner_scaler_class_paused",
			"1 while the class is paused after repeated early exits, 0 otherwise.",
			[]string{labelClass}, nil),
		classes: map[runner.ClassName]Class{},
	}
}

func (s *state) addClass(class runner.ClassName, source Class) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.classes[class] = source
}

func (s *state) Describe(descriptions chan<- *prometheus.Desc) {
	descriptions <- s.workers
	descriptions <- s.paused
}

// Collect reads the runners and the pause of each class.
func (s *state) Collect(metrics chan<- prometheus.Metric) {
	s.mu.Lock()
	classes := make(map[runner.ClassName]Class, len(s.classes))
	for class, source := range s.classes {
		classes[class] = source
	}
	s.mu.Unlock()
	for class, source := range classes {
		available, busy := source.Runners()
		paused := 0.0
		if source.Paused() {
			paused = 1
		}
		metrics <- prometheus.MustNewConstMetric(s.workers, prometheus.GaugeValue, float64(available), string(class), stateAvailable)
		metrics <- prometheus.MustNewConstMetric(s.workers, prometheus.GaugeValue, float64(busy), string(class), stateBusy)
		metrics <- prometheus.MustNewConstMetric(s.paused, prometheus.GaugeValue, paused, string(class))
	}
}
