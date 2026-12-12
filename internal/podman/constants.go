package podman

import "time"

// ClassLabel is the label that names the size class of a runner container.
const ClassLabel = "action-runner-scaler.class"

const (
	runnerUser           = "runner"
	diagnosticsDirectory = "/home/runner/_diag"
	diagnosticsSizeMiB   = 64
	pidsLimit            = "2048"
	logDriver            = "k8s-file"
	logMaximumSize       = "max-size=10m"
	jitConfigVariable    = "ACTIONS_RUNNER_INPUT_JITCONFIG"
	pytestWorkersName    = "PYTEST_XDIST_AUTO_NUM_WORKERS"
	securityOption       = "no-new-privileges"
	droppedCapability    = "ALL"
	tmpfsOptions         = "rw,exec,nosuid,mode=1777"
	runnerNameCharset    = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_."

	// The runner reads its JIT configuration from ACTIONS_RUNNER_INPUT_JITCONFIG.
	// The container root stays writable so the runner can write its JIT files into /home/runner.
	runnerCommand = "/home/runner/bin/Runner.Listener"
)

const (
	// loadTimeout bounds the read of the machine's load, so that a hung SSH session never holds the machine.
	loadTimeout     = 30 * time.Second
	loadAverageFile = "/proc/loadavg"
	memoryFile      = "/proc/meminfo"
	// memoryAvailableKey names the line of memoryFile that holds the available memory, in KiB.
	memoryAvailableKey = "MemAvailable:"
	kibibytesPerMiB    = 1024
)
