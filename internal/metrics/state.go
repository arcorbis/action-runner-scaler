package metrics

import (
	"context"
	"log/slog"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Class reports the runners and the pause of one class. *scaler.Scaler satisfies it.
type Class interface {
	// Runners returns the number of counted runners waiting for a job and the number running one.
	Runners() (available, busy int)
	// Paused reports whether the class is paused after repeated early exits.
	Paused() bool
}

// Machine reads the load of the machine that runs the runners of a class. *podman.Machine satisfies it.
type Machine interface {
	// Load returns the load of the machine. It reports false, without an error, when the machine does not run.
	Load(ctx context.Context) (runner.Load, bool, error)
}

// state is the collector of what is read at each scrape: the runners and the pause of each class, and the load of
// each machine.
type state struct {
	logger  *slog.Logger
	workers *prometheus.Desc
	paused  *prometheus.Desc
	load    *prometheus.Desc
	memory  *prometheus.Desc

	mu       sync.Mutex
	classes  map[runner.ClassName]Class
	machines map[runner.ClassName]*machine
}

// machine is the machine of one class and the outcome of its last read.
type machine struct {
	reader Machine
	mu     sync.Mutex
	// failing is true while the reads fail, so that a run of failures is logged once.
	failing bool
}

func newState(logger *slog.Logger) *state {
	return &state{
		logger: logger,
		workers: prometheus.NewDesc("cicd_worker_count",
			"Number of runners of the class, by state: available waits for a job, busy runs one.",
			[]string{labelClass, labelWorkerState}, nil),
		paused: prometheus.NewDesc("runner_scaler_class_paused",
			"1 while the class is paused after repeated early exits, 0 otherwise.",
			[]string{labelClass}, nil),
		load: prometheus.NewDesc("runner_scaler_machine_load1",
			"Load average over one minute of the machine that runs the runners of the class.",
			[]string{labelClass}, nil),
		memory: prometheus.NewDesc("runner_scaler_machine_memory_available_bytes",
			"Memory available to new processes on the machine that runs the runners of the class, in bytes.",
			[]string{labelClass}, nil),
		classes:  map[runner.ClassName]Class{},
		machines: map[runner.ClassName]*machine{},
	}
}

func (s *state) addClass(class runner.ClassName, source Class) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.classes[class] = source
}

func (s *state) addMachine(class runner.ClassName, reader Machine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.machines[class] = &machine{reader: reader}
}

func (s *state) Describe(descriptions chan<- *prometheus.Desc) {
	descriptions <- s.workers
	descriptions <- s.paused
	descriptions <- s.load
	descriptions <- s.memory
}

// Collect reads the runners and the pause of each class, and the load of each machine, each machine at once.
func (s *state) Collect(metrics chan<- prometheus.Metric) {
	s.mu.Lock()
	classes := make(map[runner.ClassName]Class, len(s.classes))
	for class, source := range s.classes {
		classes[class] = source
	}
	machines := make(map[runner.ClassName]*machine, len(s.machines))
	for class, m := range s.machines {
		machines[class] = m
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
	var wg sync.WaitGroup
	for class, m := range machines {
		wg.Go(func() {
			defer logging.Recover(s.logger)
			load, running := s.read(class, m)
			if !running {
				return
			}
			metrics <- prometheus.MustNewConstMetric(s.load, prometheus.GaugeValue, load.Average, string(class))
			metrics <- prometheus.MustNewConstMetric(s.memory, prometheus.GaugeValue, float64(load.AvailableMiB)*bytesPerMiB, string(class))
		})
	}
	wg.Wait()
}

// read returns the load of the machine within loadTimeout. A failure is logged when the previous read succeeded,
// or when it is the first read, and never twice in a row.
func (s *state) read(class runner.ClassName, m *machine) (runner.Load, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()
	load, running, err := m.reader.Load(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		m.failing = false
		return load, running
	}
	if !m.failing {
		m.failing = true
		s.logger.Warn("machine load not read", logging.Event(logging.EventMachineLoadFailed),
			slog.String(logging.AttributeClass, string(class)), logging.Error(err))
	}
	return runner.Load{}, false
}
