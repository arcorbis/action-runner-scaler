package logging

import "log/slog"

// The events of the catalogue of arcorbis/homelab-infra#65.
const (
	EventScalerStarted          = "scaler.started"
	EventScalerStopped          = "scaler.stopped"
	EventScalerFailed           = "scaler.failed"
	EventScalerPanicked         = "scaler.panicked"
	EventScaleSetServing        = "scaleset.serving"
	EventScaleSetReplaced       = "scaleset.replaced"
	EventJobAssigned            = "job.assigned"
	EventJobStarted             = "job.started"
	EventJobCompleted           = "job.completed"
	EventSessionCloseFailed     = "session.close.failed"
	EventListenerMessage        = "listener.message"
	EventRunnerOnline           = "runner.online"
	EventRunnerOffline          = "runner.offline"
	EventRunnerStarted          = "runner.started"
	EventRunnerAdopted          = "runner.adopted"
	EventRunnerDeadRemoved      = "runner.dead.removed"
	EventRunnerDeadListFailed   = "runner.dead.list.failed"
	EventRunnerContainerExited  = "runner.container.exited"
	EventContainerResources     = "runner.container.resources"
	EventRunnerVMExited         = "runner.vm.exited"
	EventRunnerVMRemoveFailed   = "runner.vm.remove.failed"
	EventRunnerVMOrphanRemoved  = "runner.vm.orphan.removed"
	EventRunnerExited           = "runner.exited"
	EventRunnerStopFailed       = "runner.stop.failed"
	EventRunnerStopped          = "runner.stopped"
	EventRunnerRemoved          = "runner.removed"
	EventRunnerRemoveFailed     = "runner.remove.failed"
	EventRunnerClassPaused      = "runner.class.paused"
	EventRepairStepDone         = "repair.step.done"
	EventRepairStepFailed       = "repair.step.failed"
	EventHostRecovered          = "host.recovered"
	EventHostResumed            = "host.resumed"
	EventHostRecoveryFailed     = "host.recovery.failed"
	EventMachineClockSkewed     = "machine.clock.skewed"
	EventMachineRestarted       = "machine.restarted"
	EventMachineLost            = "machine.lost"
	EventMachineLeftoverStopped = "machine.leftover.stopped"
	EventMachineLeftoverFailed  = "machine.leftover.stop.failed"
	EventMachineStarted         = "machine.started"
	EventMachineKept            = "machine.kept"
	EventMachineStopped         = "machine.stopped"
	EventMachineListFailed      = "machine.list.failed"
	EventMachineStopFailed      = "machine.stop.failed"
	EventMetricsServing         = "metrics.serving"
	EventKeyFileReadFailed      = "key.file.read.failed"
	EventCapacityDecided        = "capacity.decided"
	EventCapacityReserved       = "capacity.reserved"
)

// Event returns the attribute that names the event of a record.
func Event(name string) slog.Attr {
	return slog.String(eventNameKey, name)
}
