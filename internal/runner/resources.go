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

	CPUSeconds          float64
	CPUMinCores         float64
	CPUMaxCores         float64
	CPUMeanCores        float64
	CPUThrottledSeconds float64
}
