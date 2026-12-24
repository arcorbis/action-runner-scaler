package podman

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
	hiddenHostUser       = "nomap"
	imageStorage         = "/home/runner/.local/share/containers"
	visibleProc          = "unmask=/proc/*"
	tunnelDevice         = "/dev/net/tun"
	tmpfsOptions         = "rw,exec,nosuid,mode=1777"
	runnerNameCharset    = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_."

	// The runner reads its JIT configuration from ACTIONS_RUNNER_INPUT_JITCONFIG.
	// The container root stays writable so the runner can write its JIT files into /home/runner.
	runnerCommand = "/home/runner/bin/Runner.Listener"
)

// buildCapabilities are what a rootless Podman needs inside a runner container: SETUID and SETGID map its users, and
// SYS_CHROOT enters the file system of the image. The default seccomp profile and no-new-privileges stay.
var buildCapabilities = []string{"SETUID", "SETGID", "SYS_CHROOT"}

// verbs are the subcommand words of podman that name a failed command in a log.
var verbs = []string{
	"check", "container", "exec", "image", "info", "init", "inspect", "kill", "list", "machine", "ps", "pull", "rm",
	"run", "ssh", "start", "stop", "system", "wait",
}
