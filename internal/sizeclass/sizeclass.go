package sizeclass

import (
	"fmt"
	"slices"
)

// Name identifies a size class and is the label a workflow selects with runs-on.
type Name string

// Architecture is the CPU architecture label of a host.
type Architecture string

const (
	// ARM64 is the label of an Apple silicon or ARM Linux host.
	ARM64 Architecture = "ARM64"
	// X64 is the label of an x86-64 host.
	X64 Architecture = "X64"
)

const systemLabel = "linux"

// Class is the resources one runner container receives.
type Class struct {
	Name      Name
	CPUs      int
	MemoryMiB int
	// ShmMiB is the size of /dev/shm in MiB and counts toward MemoryMiB.
	ShmMiB int
	// WorkMiB is the size of the in-memory work directory, charged to MemoryMiB.
	WorkMiB int
}

var classes = []Class{
	{Name: "small", CPUs: 1, MemoryMiB: 1024, ShmMiB: 256, WorkMiB: 512},
	{Name: "medium", CPUs: 2, MemoryMiB: 4096, ShmMiB: 1024, WorkMiB: 2048},
	{Name: "large", CPUs: 4, MemoryMiB: 8192, ShmMiB: 2048, WorkMiB: 4096},
}

// All returns the classes from the smallest to the largest.
func All() []Class {
	return slices.Clone(classes)
}

// Lookup returns the class of a name, or an error naming it.
func Lookup(name string) (Class, error) {
	for _, class := range classes {
		if string(class.Name) == name {
			return class, nil
		}
	}
	return Class{}, fmt.Errorf("unknown size class %q", name)
}

// Labels returns the labels of a runner of the class: its name, the system and the architecture.
func (c Class) Labels(architecture Architecture) []string {
	return []string{string(c.Name), systemLabel, string(architecture)}
}
