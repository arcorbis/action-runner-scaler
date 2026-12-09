package sizeclass

import (
	"slices"
	"strings"
	"testing"
)

func TestLookupReturnsTheLimitsOfEachClass(t *testing.T) {
	cases := []struct {
		name      string
		cpus      int
		memoryMiB int
	}{
		{"small", 1, 2048},
		{"medium", 3, 5120},
		{"large", 4, 8192},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			class, err := Lookup(c.name)
			if err != nil {
				t.Fatalf("Lookup(%q): %v", c.name, err)
			}
			if class.Name != Name(c.name) || class.CPUs != c.cpus || class.MemoryMiB != c.memoryMiB {
				t.Fatalf("Lookup(%q) = %+v", c.name, class)
			}
		})
	}
}

func TestLookupReturnsTheSharedMemoryOfEachClass(t *testing.T) {
	want := map[string]int{"small": 256, "medium": 1024, "large": 2048}
	for name, shm := range want {
		class, err := Lookup(name)
		if err != nil {
			t.Fatal(err)
		}
		if class.ShmMiB != shm {
			t.Errorf("%s shared memory = %d MiB, want %d", name, class.ShmMiB, shm)
		}
	}
}

func TestLookupNamesTheUnknownClass(t *testing.T) {
	_, err := Lookup("huge")
	if err == nil || !strings.Contains(err.Error(), "huge") {
		t.Fatalf("Lookup(%q) error = %v, want one naming the class", "huge", err)
	}
}

func TestSharedMemoryFitsWithinEachClass(t *testing.T) {
	for _, class := range All() {
		if class.ShmMiB <= 0 || class.ShmMiB >= class.MemoryMiB {
			t.Errorf("%s shared memory = %d MiB, want between 0 and %d MiB exclusive", class.Name, class.ShmMiB, class.MemoryMiB)
		}
	}
}

func TestLookupIsCaseSensitive(t *testing.T) {
	if _, err := Lookup("Small"); err == nil {
		t.Fatal("Lookup(\"Small\") accepted a class written with another case")
	}
}

func TestAllListsTheClassesFromTheSmallestToTheLargest(t *testing.T) {
	var names []Name
	for _, class := range All() {
		names = append(names, class.Name)
	}
	if want := []Name{"small", "medium", "large"}; !slices.Equal(names, want) {
		t.Fatalf("All() names = %v, want %v", names, want)
	}
}

func TestAllReturnsACopy(t *testing.T) {
	All()[0].CPUs = 99
	if got := All()[0].CPUs; got != 1 {
		t.Fatalf("a caller changed the small class to %d CPUs", got)
	}
}

func TestLabelsPutTheClassFirstThenTheSystem(t *testing.T) {
	cases := []struct {
		class string
		arch  Architecture
		want  []string
	}{
		{"small", ARM64, []string{"small", "linux", "ARM64"}},
		{"large", X64, []string{"large", "linux", "X64"}},
	}
	for _, c := range cases {
		class, err := Lookup(c.class)
		if err != nil {
			t.Fatal(err)
		}
		if got := class.Labels(c.arch); !slices.Equal(got, c.want) {
			t.Fatalf("%s.Labels(%s) = %v, want %v", c.class, c.arch, got, c.want)
		}
	}
}
