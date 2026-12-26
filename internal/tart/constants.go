package tart

import "time"

const (
	// remoteCommand reads the JIT configuration from standard input, so that it never appears in an argument.
	remoteCommand = "IFS= read -r ACTIONS_RUNNER_INPUT_JITCONFIG; export ACTIONS_RUNNER_INPUT_JITCONFIG; exec ~/actions-runner/bin/Runner.Listener run"
	// ipMargin bounds `tart ip` beyond its own wait for the boot.
	ipMargin = 30 * time.Second
	// removeTimeout bounds the stop and the deletion of a VM after its runner ended.
	removeTimeout = 2 * time.Minute
	// pollInterval is the time between two lists of the VMs while a Wait waits.
	pollInterval = 5 * time.Second
	// aliveInterval is the time between two keepalive probes of SSH. After aliveCountMax probes without an answer,
	// SSH ends the session, so that a VM that went away ends its runner within a minute.
	aliveInterval = 15 * time.Second
	aliveCountMax = 4
	// stderrBytes bounds the part of an error output that an error carries.
	stderrBytes = 512
	// waitDelay bounds the wait for the output of a program that ended or was killed.
	waitDelay = 3 * time.Second

	// The VMs of a build are named after the image with these suffixes.
	candidateSuffix = "-candidate"
	verifySuffix    = "-verify"
	previousSuffix  = "-previous"
	// imageDiskGB is the disk of the image: the disk of the base image is too small for Xcode, the iOS simulator
	// and the jobs.
	imageDiskGB = "100"
	// guestPollInterval is the time between two tries to reach a booting guest.
	guestPollInterval = 2 * time.Second
	// cleanupTimeout bounds the deletion of the VMs of a build that failed or was cancelled. It stays within the 20
	// seconds launchd waits for an agent to exit.
	cleanupTimeout = 10 * time.Second
)
