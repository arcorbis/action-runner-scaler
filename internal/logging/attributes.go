package logging

import (
	"log/slog"
	"time"
)

// The attribute names of the catalogue of arcorbis/homelab-infra#65.
const (
	AttributeClassCount          = "runner.class.count"
	AttributeClass               = "runner.class"
	AttributeScaleSetID          = "runner.scale_set.id"
	AttributeScaleSetMaxRunners  = "runner.scale_set.max_runners"
	AttributeScaleSetLabels      = "runner.scale_set.labels"
	AttributeReplacedLabels      = "runner.scale_set.replaced_labels"
	AttributeRunnerID            = "runner.id"
	AttributeOnlineDuration      = "runner.online.duration"
	AttributeOfflineDuration     = "runner.offline.duration"
	AttributeExitCode            = "process.exit.code"
	AttributeDuration            = "runner.duration"
	AttributeBusy                = "runner.busy"
	AttributeStopReason          = "runner.stop.reason"
	AttributeIdleDuration        = "runner.idle.duration"
	AttributeEarlyExits          = "runner.early_exits"
	AttributePauseDuration       = "runner.pause.duration"
	AttributeRepairStep          = "runner.repair.step"
	AttributeRecoveryDuration    = "host.recovery.duration"
	AttributeHostSleepDuration   = "host.sleep.duration"
	AttributeMachineClockSkew    = "runner.machine.clock.skew"
	AttributeBusyCount           = "runner.busy.count"
	AttributeMachineName         = "runner.machine.name"
	AttributeLeftoverPID         = "process.pid"
	AttributeErrorType           = "error.type"
	AttributeExceptionType       = "exception.type"
	AttributeExceptionMessage    = "exception.message"
	AttributeExceptionStacktrace = "exception.stacktrace"
	AttributeRepository          = "vcs.repository.name"
	AttributeWorkflow            = "cicd.pipeline.name"
	AttributeWorkflowRunID       = "cicd.pipeline.run.id"
	AttributeJobName             = "cicd.pipeline.task.name"
	AttributeJobID               = "cicd.pipeline.task.run.id"
	AttributeJobResult           = "cicd.pipeline.task.run.result"
	AttributeJobQueueDuration    = "job.queue.duration"
	AttributeJobDuration         = "job.duration"
	AttributeCapacityGranted     = "runner.capacity.granted"
	AttributeCapacityReason      = "runner.capacity.reason"
	AttributeCapacityFreeCPUs    = "runner.capacity.cpus.free"
	AttributeCapacityFreeMemory  = "runner.capacity.memory.free"
	AttributeCapacityWait        = "runner.capacity.wait.duration"
	AttributeImageChanged        = "image.changed"
	AttributeImageXcodeVersion   = "image.xcode.version"
	AttributeImageXcodeBuild     = "image.xcode.build"
	AttributeImageRunnerVersion  = "image.runner.version"
	AttributeImageBuildDuration  = "image.build.duration"
	AttributeImageSkipReason     = "image.build.skip.reason"
)

// The values of image.build.skip.reason.
const (
	ImageSkipBusy     = "busy"
	ImageSkipDisk     = "disk"
	ImageSkipFailures = "failures"
)

// The values of runner.stop.reason.
const (
	StopReasonHandover    = "handover"
	StopReasonHostResumed = "host_resumed"
	StopReasonIdle        = "idle"
	StopReasonSurplus     = "surplus"
)

// The values of runner.repair.step.
const (
	RepairStepSystemCheck = "system_check"
	RepairStepPull        = "pull"
)

// Seconds returns a duration attribute as a number of seconds.
func Seconds(key string, duration time.Duration) slog.Attr {
	return slog.Float64(key, duration.Seconds())
}
