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

// systemLabels holds the system label of the runners of each backend.
var systemLabels = map[Backend]string{
	BackendPodman: "linux",
	BackendMacOS:  "macOS",
}

// Class is a kind of runner: its backend and the resources one runner container receives.
type Class struct {
	Name    ClassName
	Backend Backend
	// CPUs, MemoryMiB and ShmMiB are zero for a class whose runners run in no container.
	CPUs      int
	MemoryMiB int
	// ShmMiB is the size of /dev/shm in MiB and counts toward MemoryMiB.
	ShmMiB int
}

var classes = []Class{
	{Name: "small", Backend: BackendPodman, CPUs: 1, MemoryMiB: 2048, ShmMiB: 256},
	{Name: "medium", Backend: BackendPodman, CPUs: 3, MemoryMiB: 5120, ShmMiB: 1024},
	{Name: "large", Backend: BackendPodman, CPUs: 4, MemoryMiB: 8192, ShmMiB: 2048},
}

// macOS is the class of the runners in a macOS VM. The VM image sets its resources.
var macOS = Class{Name: "macos", Backend: BackendMacOS}

// Classes returns the Podman classes from the smallest to the largest.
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

// Labels returns the labels of a runner of the class: its name, the system label of its backend and the architecture.
func (c Class) Labels(architecture Architecture) []string {
	return []string{string(c.Name), systemLabels[c.Backend], string(architecture)}
}
