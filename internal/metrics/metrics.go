package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Config holds what a Registry needs. Every field is optional.
type Config struct {
	// Version is the release of the scaler, the label of runner_scaler_build_info.
	Version string
	// Now is the clock of the last message of a listener. Nil reads the system clock.
	Now func() time.Time
}

// Registry holds the metrics of the scaler, with the Go and process collectors, on a registry of its own.
// A nil *Registry records nothing.
type Registry struct {
	registry    *prometheus.Registry
	now         func() time.Time
	state       *state
	maxRunners  *prometheus.GaugeVec
	queue       *prometheus.HistogramVec
	duration    *prometheus.HistogramVec
	exits       *prometheus.CounterVec
	nonZero     *prometheus.CounterVec
	memory      *prometheus.HistogramVec
	cpu         *prometheus.HistogramVec
	oomKills    *prometheus.CounterVec
	lastMessage *prometheus.GaugeVec
	errors      *prometheus.CounterVec
}

// New returns a registry that holds every metric of the scaler.
func New(config Config) *Registry {
	now := config.Now
	if now == nil {
		now = time.Now
	}
	r := &Registry{
		registry: prometheus.NewRegistry(),
		now:      now,
		state:    newState(),
		maxRunners: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "runner_scaler_max_runners",
			Help: "Largest number of runners of the class at once.",
		}, []string{labelClass}),
		queue: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "runner_scaler_job_queue_duration_seconds",
			Help:    "Time from the queueing of a job to its runner, in seconds.",
			Buckets: queueBuckets,
		}, []string{labelClass, labelRepository}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "runner_scaler_job_duration_seconds",
			Help:    "Time a completed job ran on its runner, in seconds, by result.",
			Buckets: durationBuckets,
		}, []string{labelClass, labelRepository, labelResult}),
		exits: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "runner_scaler_runner_exits_total",
			Help: "Runners of the class that ended, by reason.",
		}, []string{labelClass, labelReason}),
		nonZero: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "runner_scaler_runner_nonzero_exits_total",
			Help: "Runners of the class whose container or VM exited with a code other than 0.",
		}, []string{labelClass}),
		memory: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "runner_scaler_container_memory_bytes",
			Help:    "Memory use over each runner container's observed window, by statistic.",
			Buckets: prometheus.ExponentialBuckets(128*1024*1024, 2, 8),
		}, []string{labelClass, labelStatistic}),
		cpu: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "runner_scaler_container_cpu_cores",
			Help:    "CPU cores used over each runner container's observed window, by statistic.",
			Buckets: []float64{0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 4, 8},
		}, []string{labelClass, labelStatistic}),
		oomKills: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "runner_scaler_container_oom_kills_total",
			Help: "Number of cgroup OOM kills observed in sampled runner containers.",
		}, []string{labelClass}),
		lastMessage: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "runner_scaler_listener_last_message_timestamp_seconds",
			Help: "Unix time of the last answer to a poll of the listener of the class, in seconds.",
		}, []string{labelClass}),
		errors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "cicd_system_errors_total",
			Help: "Failures of a component of the scaler, by component and by the Go type of the error.",
		}, []string{labelComponent, labelErrorType}),
	}
	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "runner_scaler_build_info",
		Help: "Always 1, with the version of the scaler as a label.",
	}, []string{labelVersion})
	buildInfo.WithLabelValues(config.Version).Set(1)
	r.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		buildInfo, r.state, r.maxRunners, r.queue, r.duration, r.exits, r.nonZero, r.lastMessage, r.errors,
		r.memory, r.cpu, r.oomKills,
	)
	return r
}

// Gatherer returns the registry that the endpoint serves.
func (r *Registry) Gatherer() prometheus.Gatherer {
	return r.registry
}

// SetMaxRunners sets the largest number of runners of the class at once.
func (r *Registry) SetMaxRunners(class runner.ClassName, maximum int) {
	if r == nil {
		return
	}
	r.maxRunners.WithLabelValues(string(class)).Set(float64(maximum))
}

// AddClass reads the runners and the pause of the class from source at each scrape.
func (r *Registry) AddClass(class runner.ClassName, source Class) {
	if r == nil {
		return
	}
	r.state.addClass(class, source)
}

// Polled stamps the time of the last answer to a poll of the listener of the class.
func (r *Registry) Polled(class runner.ClassName) {
	if r == nil {
		return
	}
	now := r.now()
	r.lastMessage.WithLabelValues(string(class)).Set(float64(now.Unix()) + float64(now.Nanosecond())/float64(time.Second))
}

// JobStarted observes how long a job waited from its queueing to its runner. Zero, unknown, is not observed.
func (r *Registry) JobStarted(class runner.ClassName, repository string, waited time.Duration) {
	if r == nil || waited <= 0 {
		return
	}
	r.queue.WithLabelValues(string(class), repository).Observe(waited.Seconds())
}

// JobCompleted observes how long a completed job ran on its runner, by result. Zero, unknown, is not observed.
func (r *Registry) JobCompleted(class runner.ClassName, repository, result string, ran time.Duration) {
	if r == nil || ran <= 0 {
		return
	}
	r.duration.WithLabelValues(string(class), repository, result).Observe(ran.Seconds())
}

// RunnerExited counts a runner of the class that ended, by reason.
func (r *Registry) RunnerExited(class runner.ClassName, reason string) {
	if r == nil {
		return
	}
	r.exits.WithLabelValues(string(class), reason).Inc()
}

// NonZeroExit counts a runner of the class whose container or VM exited with a code other than 0.
func (r *Registry) NonZeroExit(class runner.ClassName) {
	if r == nil {
		return
	}
	r.nonZero.WithLabelValues(string(class)).Inc()
}

// ContainerResources records one observation per sampled runner and its observed OOM kills.
func (r *Registry) ContainerResources(class runner.ClassName, usage runner.ContainerResources) {
	if r == nil || usage.Samples == 0 {
		return
	}
	label := string(class)
	r.memory.WithLabelValues(label, "minimum").Observe(float64(usage.MemoryMinBytes))
	r.memory.WithLabelValues(label, "peak").Observe(float64(usage.MemoryPeakBytes))
	r.oomKills.WithLabelValues(label).Add(float64(usage.OOMKills))
	if usage.WorkingSetKnown {
		r.memory.WithLabelValues(label, "working_set_peak").Observe(float64(usage.WorkingSetPeakBytes))
	}
	if usage.Samples > 1 {
		r.memory.WithLabelValues(label, "mean").Observe(usage.MemoryMeanBytes)
		if usage.WorkingSetKnown {
			r.memory.WithLabelValues(label, "working_set_mean").Observe(usage.WorkingSetMeanBytes)
		}
		r.cpu.WithLabelValues(label, "minimum").Observe(usage.CPUMinCores)
		r.cpu.WithLabelValues(label, "maximum").Observe(usage.CPUMaxCores)
		r.cpu.WithLabelValues(label, "mean").Observe(usage.CPUMeanCores)
	}
}

// ListenerError counts a failure of the message session of a listener.
func (r *Registry) ListenerError(err error) {
	r.systemError(componentListener, err)
}

// RegistrationError counts a failure of a runner registration with GitHub.
func (r *Registry) RegistrationError(err error) {
	r.systemError(componentRegistration, err)
}

// PodmanError counts a failure of podman or of its machine.
func (r *Registry) PodmanError(err error) {
	r.systemError(componentPodman, err)
}

// TartError counts a failure of tart.
func (r *Registry) TartError(err error) {
	r.systemError(componentTart, err)
}

// systemError counts a failure of the component, by the error.type of its log line.
func (r *Registry) systemError(component string, err error) {
	if r == nil || err == nil {
		return
	}
	r.errors.WithLabelValues(component, logging.ErrorType(err)).Inc()
}
