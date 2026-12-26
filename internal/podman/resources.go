package podman

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

const (
	resourceSampleInterval = 5 * time.Second
	resourceSampleTimeout  = 2 * time.Second
	cgroupPath             = "/sys/fs/cgroup/"
)

type resourceSample struct {
	at             time.Time
	memory, peak   uint64
	cpu, throttled uint64
	oomKills       uint64
	// workingSet is memory minus the inactive file cache of memory.stat; hasWorkingSet is false when memory.stat
	// gave no inactive_file.
	workingSet    uint64
	hasWorkingSet bool
}

// readResourceSample reads the cgroup inside the runner, including through Podman's remote API.
// The command reads kernel files only and writes no environment or job output.
func (r *Runtime) readResourceSample(ctx context.Context, name string) (resourceSample, bool) {
	ctx, cancel := context.WithTimeout(ctx, resourceSampleTimeout)
	defer cancel()
	output, err := r.output(ctx, "exec", "--", name, "/bin/cat", cgroupPath+"memory.current", cgroupPath+"memory.peak", cgroupPath+"cpu.stat", cgroupPath+"memory.events",
		cgroupPath+"memory.stat")
	if err != nil {
		return resourceSample{}, false
	}
	return parseResourceSample(time.Now(), output)
}

func parseResourceSample(at time.Time, output string) (resourceSample, bool) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) < 2 {
		return resourceSample{}, false
	}
	memory, memoryErr := strconv.ParseUint(lines[0], 10, 64)
	peak, peakErr := strconv.ParseUint(lines[1], 10, 64)
	values := make(map[string]uint64)
	for _, line := range lines[2:] {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			if value, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				values[fields[0]] = value
			}
		}
	}
	cpu, hasCPU := values["usage_usec"]
	throttled, hasThrottle := values["throttled_usec"]
	oomKills, hasOOM := values["oom_kill"]
	sample := resourceSample{at: at, memory: memory, peak: peak, cpu: cpu, throttled: throttled, oomKills: oomKills}
	if inactiveFile, ok := values["inactive_file"]; ok {
		sample.workingSet = memory - min(inactiveFile, memory)
		sample.hasWorkingSet = true
	}
	return sample, memoryErr == nil && peakErr == nil && hasCPU && hasThrottle && hasOOM
}

type resourceWindow struct {
	usage          runner.ContainerResources
	previous       resourceSample
	memoryArea     float64
	workingSetArea float64
}

func (w *resourceWindow) add(sample resourceSample) {
	u := &w.usage
	if u.Samples == 0 {
		u.MemoryMinBytes = sample.memory
		u.WorkingSetKnown = sample.hasWorkingSet
	} else {
		elapsed := sample.at.Sub(w.previous.at)
		if elapsed <= 0 || sample.cpu < w.previous.cpu || sample.throttled < w.previous.throttled {
			return
		}
		cpuSeconds := float64(sample.cpu-w.previous.cpu) / 1e6
		cores := cpuSeconds / elapsed.Seconds()
		if u.Samples == 1 {
			u.CPUMinCores = cores
		}
		u.CPUMinCores = min(u.CPUMinCores, cores)
		u.CPUMaxCores = max(u.CPUMaxCores, cores)
		u.CPUSeconds += cpuSeconds
		u.CPUThrottledSeconds += float64(sample.throttled-w.previous.throttled) / 1e6
		u.Window += elapsed
		u.CPUMeanCores = u.CPUSeconds / u.Window.Seconds()
		w.memoryArea += (float64(w.previous.memory) + float64(sample.memory)) / 2 * elapsed.Seconds()
		u.MemoryMeanBytes = w.memoryArea / u.Window.Seconds()
		u.WorkingSetKnown = u.WorkingSetKnown && sample.hasWorkingSet
		if u.WorkingSetKnown {
			w.workingSetArea += (float64(w.previous.workingSet) + float64(sample.workingSet)) / 2 * elapsed.Seconds()
			u.WorkingSetMeanBytes = w.workingSetArea / u.Window.Seconds()
		}
	}
	if u.WorkingSetKnown {
		u.WorkingSetPeakBytes = max(u.WorkingSetPeakBytes, sample.workingSet)
	} else {
		u.WorkingSetPeakBytes, u.WorkingSetMeanBytes = 0, 0
	}
	u.MemoryMinBytes = min(u.MemoryMinBytes, sample.memory)
	u.MemoryPeakBytes = max(u.MemoryPeakBytes, sample.peak, sample.memory)
	u.OOMKills = max(u.OOMKills, sample.oomKills)
	u.Samples++
	w.previous = sample
}

func (r *Runtime) sampleResources(ctx context.Context, request runner.Request) {
	if r.Logger == nil && r.Metrics == nil {
		return
	}
	window := resourceWindow{}
	ticker := time.NewTicker(resourceSampleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if window.usage.Samples > 0 {
				window.usage.MemoryLimitBytes = uint64(request.Class.MemoryMiB) << 20
				r.reportResources(request, window.usage)
			}
			return
		case <-ticker.C:
			if sample, ok := r.readResourceSample(ctx, request.Name); ok {
				window.add(sample)
			}
		}
	}
}

func (r *Runtime) reportResources(request runner.Request, usage runner.ContainerResources) {
	attributes := []slog.Attr{
		logging.Event(logging.EventContainerResources),
		slog.String(logging.AttributeRunnerID, runner.ID(request.Name)),
		slog.String(logging.AttributeClass, string(request.Class.Name)),
		slog.Int("runner.container.samples", usage.Samples),
		logging.Seconds("runner.container.sample.duration", usage.Window),
		slog.Uint64("runner.container.memory.min", usage.MemoryMinBytes),
		slog.Uint64("runner.container.memory.peak", usage.MemoryPeakBytes),
		slog.Uint64("runner.container.memory.limit", usage.MemoryLimitBytes),
		slog.Uint64("runner.container.memory.oom_kills", usage.OOMKills),
		slog.Int("runner.container.cpu.limit", request.Class.CPUs),
	}
	if request.Job != nil {
		attributes = append(attributes, request.Job()...)
	}
	if usage.WorkingSetKnown {
		attributes = append(attributes, slog.Uint64("runner.container.memory.working_set.peak", usage.WorkingSetPeakBytes))
	}
	if usage.Samples > 1 {
		attributes = append(attributes,
			slog.Float64("runner.container.memory.mean", usage.MemoryMeanBytes),
			slog.Float64("container.cpu.time", usage.CPUSeconds),
			slog.Float64("runner.container.cpu.min", usage.CPUMinCores),
			slog.Float64("runner.container.cpu.max", usage.CPUMaxCores),
			slog.Float64("container.cpu.usage", usage.CPUMeanCores),
			slog.Float64("runner.container.cpu.throttled.duration", usage.CPUThrottledSeconds),
		)
		if usage.WorkingSetKnown {
			attributes = append(attributes, slog.Float64("runner.container.memory.working_set.mean", usage.WorkingSetMeanBytes))
		}
	}
	r.logger().LogAttrs(context.Background(), slog.LevelInfo, "runner container resources recorded", attributes...)
	recorderOr(r.Metrics).ContainerResources(request.Class.Name, usage)
}
