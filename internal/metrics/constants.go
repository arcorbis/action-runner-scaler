package metrics

import "time"

// The label names. A label takes bounded values only: never a runner, run or job ID, a job or workflow name, a branch, a host or an address.
const (
	labelClass       = "runner_class"
	labelWorkerState = "cicd_worker_state"
	labelRepository  = "vcs_repository_name"
	labelResult      = "cicd_pipeline_task_run_result"
	labelReason      = "reason"
	labelComponent   = "cicd_system_component"
	labelErrorType   = "error_type"
	labelVersion     = "version"
)

// The values of cicd_worker_state.
const (
	stateAvailable = "available"
	stateBusy      = "busy"
)

// The values of cicd_system_component.
const (
	componentListener     = "listener"
	componentRegistration = "registration"
	componentPodman       = "podman"
	componentTart         = "tart"
)

const (
	bytesPerMiB = 1 << 20
	// loadTimeout bounds the read of the load of a machine during a scrape.
	loadTimeout = 5 * time.Second
	// metricsPath is the one path the endpoint serves.
	metricsPath = "/metrics"
	// The timeouts of the endpoint. A scrape of the registry reads the load of a machine within loadTimeout.
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = time.Minute
	shutdownTimeout   = 5 * time.Second
	maxHeaderBytes    = 1 << 14
)

// The buckets of the histograms, in seconds.
var (
	queueBuckets    = []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600}
	durationBuckets = []float64{10, 30, 60, 120, 300, 600, 1200, 1800, 3600, 7200}
)
