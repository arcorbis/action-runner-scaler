package runner

import "time"

// ContainerResources summarizes observations from one Linux container's cgroup.
type ContainerResources struct {
	Samples int
	Window  time.Duration

	MemoryMinBytes   uint64
	MemoryPeakBytes  uint64
	MemoryMeanBytes  float64
	MemoryLimitBytes uint64
	OOMKills         uint64

	// WorkingSetKnown reports whether every sample read the working set: the memory in use minus the inactive file
	// cache, which the kernel reclaims first. WorkingSetPeakBytes is the largest sampled value.
	WorkingSetKnown     bool
	WorkingSetPeakBytes uint64
	WorkingSetMeanBytes float64

	CPUSeconds          float64
	CPUMinCores         float64
	CPUMaxCores         float64
	CPUMeanCores        float64
	CPUThrottledSeconds float64
}
