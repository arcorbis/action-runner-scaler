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
		workMiB   int
	}{
		{"small", 1, 1024, 512},
		{"medium", 2, 4096, 2048},
		{"large", 4, 8192, 4096},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			class, err := Lookup(c.name)
			if err != nil {
				t.Fatalf("Lookup(%q): %v", c.name, err)
			}
			if class.Name != Name(c.name) || class.CPUs != c.cpus || class.MemoryMiB != c.memoryMiB || class.WorkMiB != c.workMiB {
				t.Fatalf("Lookup(%q) = %+v", c.name, class)
			}
		})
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
