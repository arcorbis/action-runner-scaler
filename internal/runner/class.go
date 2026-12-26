package runner

import (
	"fmt"
	"slices"
)

// ClassName identifies a size class and is the label a workflow selects with runs-on.
type ClassName string

// Architecture is the CPU architecture label of a host.
type Architecture string

const (
	// ARM64 is the label of an Apple silicon or ARM Linux host.
	ARM64 Architecture = "ARM64"
	// X64 is the label of an x86-64 host.
	X64 Architecture = "X64"
)

// Backend is what runs the runners of a class.
type Backend string

const (
	// BackendPodman runs each runner in a Linux container.
	BackendPodman Backend = "podman"
	// BackendMacOS runs each runner in a disposable macOS VM.
	BackendMacOS Backend = "macos"
)

// SelfHosted is the label that every runner of the scaler carries, as GitHub's own self-hosted runners do.
const SelfHosted = "self-hosted"

// systemLabels holds the system label of the runners of each backend, spelled as GitHub spells its own.
var systemLabels = map[Backend]string{
	BackendPodman: "Linux",
	BackendMacOS:  "macOS",
}

// Class is a kind of runner: its backend and the resources one runner container receives.
type Class struct {
	Name    ClassName
	Backend Backend
	// Size is the size label of the runners: the name of a Podman class, the size of the VM for the macos class.
	Size string
	// CPUs, MemoryMiB and ShmMiB are zero for a class whose runners run in no container.
	CPUs      int
	MemoryMiB int
	// ShmMiB is the size of /dev/shm in MiB and counts toward MemoryMiB.
	ShmMiB int
	// BuildsImages is true for a class whose jobs build container images inside their runner container.
	BuildsImages bool
	// StartsContainers is true for a class whose jobs also start containers inside their runner container.
	StartsContainers bool
}

// The suffix of a class tells its memory against the class of the same size. The CPUs and the shared memory are the same.
const (
	// LowMemorySuffix gives the memory of the previous size.
	LowMemorySuffix = "-lm"
	// HighMemorySuffix gives twice the memory, at most the memory of the next size.
	HighMemorySuffix = "-hm"
	// ExtraHighMemorySuffix gives the memory of the size after the next.
	ExtraHighMemorySuffix = "-xhm"
)

// classes gives each size its number of CPUs and 2 GiB of memory per CPU, and a suffix changes the memory. The classes
// image and e2e follow what their jobs use: 0.7 GiB and 1.5 GiB at most, over 2,963 jobs in December 2026.
var classes = []Class{
	podmanClass("xsmall", 1, 2048, 256),
	podmanClass("xsmall"+HighMemorySuffix, 1, 4096, 256),
	podmanClass("xsmall"+ExtraHighMemorySuffix, 1, 6144, 256),
	podmanClass("small", 2, 4096, 512),
	podmanClass("small"+HighMemorySuffix, 2, 6144, 512),
	podmanClass("medium", 3, 6144, 1024),
	podmanClass("medium"+HighMemorySuffix, 3, 8192, 1024),
	podmanClass("large"+LowMemorySuffix, 4, 6144, 2048),
	podmanClass("large", 4, 8192, 2048),
	podmanClass("large"+HighMemorySuffix, 4, 12288, 2048),
	podmanClass("xlarge", 6, 12288, 2048),
	imageClass("image", 2, 2048, 512),
	containerClass("e2e", 3, 3072, 1024),
}

func podmanClass(name ClassName, cpus, memoryMiB, shmMiB int) Class {
	return Class{Name: name, Backend: BackendPodman, Size: string(name), CPUs: cpus, MemoryMiB: memoryMiB, ShmMiB: shmMiB}
}

// imageClass returns a Podman class whose jobs build container images.
func imageClass(name ClassName, cpus, memoryMiB, shmMiB int) Class {
	class := podmanClass(name, cpus, memoryMiB, shmMiB)
	class.BuildsImages = true
	return class
}

// containerClass returns a Podman class whose jobs build container images and start containers.
func containerClass(name ClassName, cpus, memoryMiB, shmMiB int) Class {
	class := imageClass(name, cpus, memoryMiB, shmMiB)
	class.StartsContainers = true
	return class
}

// macOS is the class of the runners in a macOS VM. The VM image sets its resources.
var macOS = Class{Name: "macos", Backend: BackendMacOS, Size: "medium"}

// Classes returns the Podman classes from the smallest to the largest, then the class that builds images and the class that starts
// containers.
func Classes() []Class {
	return slices.Clone(classes)
}

// MacOS returns the class of the runners in a macOS VM.
func MacOS() Class {
	return macOS
}

// LookupClass returns the class of a name, Podman or macOS, or an error naming it.
func LookupClass(name string) (Class, error) {
	for _, class := range append(Classes(), macOS) {
		if string(class.Name) == name {
			return class, nil
		}
	}
	return Class{}, fmt.Errorf("unknown size class %q", name)
}

// Labels returns the labels of a runner of the class: self-hosted, the system of its backend, the architecture and the size.
func (c Class) Labels(architecture Architecture) []string {
	return []string{SelfHosted, systemLabels[c.Backend], string(architecture), c.Size}
}
