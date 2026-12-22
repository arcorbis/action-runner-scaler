package runner_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

func TestLookupReturnsTheLimitsOfEachClass(t *testing.T) {
	cases := []struct {
		name      string
		cpus      int
		memoryMiB int
	}{
		{"xsmall", 1, 2048},
		{"xsmall-hm", 1, 4096},
		{"small", 2, 4096},
		{"small-hm", 2, 8192},
		{"medium", 3, 6144},
		{"medium-hm", 3, 12288},
		{"large", 4, 8192},
		{"large-hm", 4, 16384},
		{"xlarge", 6, 12288},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			class, err := runner.LookupClass(c.name)
			if err != nil {
				t.Fatalf("LookupClass(%q): %v", c.name, err)
			}
			if class.Name != runner.ClassName(c.name) || class.CPUs != c.cpus || class.MemoryMiB != c.memoryMiB {
				t.Fatalf("LookupClass(%q) = %+v", c.name, class)
			}
		})
	}
}

func TestLookupReturnsTheSharedMemoryOfEachClass(t *testing.T) {
	want := map[string]int{
		"xsmall": 256, "xsmall-hm": 256, "small": 512, "small-hm": 512, "medium": 1024, "medium-hm": 1024,
		"large": 2048, "large-hm": 2048, "xlarge": 2048,
	}
	for name, shm := range want {
		class, err := runner.LookupClass(name)
		if err != nil {
			t.Fatal(err)
		}
		if class.ShmMiB != shm {
			t.Errorf("%s shared memory = %d MiB, want %d", name, class.ShmMiB, shm)
		}
	}
}

func TestLookupNamesTheUnknownClass(t *testing.T) {
	_, err := runner.LookupClass("huge")
	if err == nil || !strings.Contains(err.Error(), "huge") {
		t.Fatalf("LookupClass(%q) error = %v, want one naming the class", "huge", err)
	}
}

func TestSharedMemoryFitsWithinEachClass(t *testing.T) {
	for _, class := range runner.Classes() {
		if class.ShmMiB <= 0 || class.ShmMiB >= class.MemoryMiB {
			t.Errorf("%s shared memory = %d MiB, want between 0 and %d MiB exclusive", class.Name, class.ShmMiB, class.MemoryMiB)
		}
	}
}

func TestLookupIsCaseSensitive(t *testing.T) {
	if _, err := runner.LookupClass("Small"); err == nil {
		t.Fatal("LookupClass(\"Small\") accepted a class written with another case")
	}
}

func TestAllListsTheClassesFromTheSmallestToTheLargest(t *testing.T) {
	var names []runner.ClassName
	for _, class := range runner.Classes() {
		names = append(names, class.Name)
	}
	want := []runner.ClassName{"xsmall", "xsmall-hm", "small", "small-hm", "medium", "medium-hm", "large", "large-hm", "xlarge"}
	if !slices.Equal(names, want) {
		t.Fatalf("Classes() names = %v, want %v", names, want)
	}
}

func TestEachClassHasTwoGiBPerCPUAndTheHighMemoryVariantDoublesIt(t *testing.T) {
	for _, class := range runner.Classes() {
		base, highMemory := strings.CutSuffix(string(class.Name), runner.HighMemorySuffix)
		want := 2048 * class.CPUs
		if highMemory {
			want *= 2
			found, err := runner.LookupClass(base)
			if err != nil {
				t.Fatalf("%s has no base class: %v", class.Name, err)
			}
			if found.CPUs != class.CPUs || found.ShmMiB != class.ShmMiB {
				t.Errorf("%s = %+v, want the CPUs and shared memory of %+v", class.Name, class, found)
			}
		}
		if class.MemoryMiB != want {
			t.Errorf("%s memory = %d MiB, want %d", class.Name, class.MemoryMiB, want)
		}
		if class.MemoryMiB%1024 != 0 {
			t.Errorf("%s memory = %d MiB, not whole GiB", class.Name, class.MemoryMiB)
		}
	}
}

func TestEachPodmanClassRunsOnPodman(t *testing.T) {
	for _, class := range runner.Classes() {
		if class.Backend != runner.BackendPodman {
			t.Errorf("%s backend = %q, want %q", class.Name, class.Backend, runner.BackendPodman)
		}
	}
}

func TestTheMacOSClassRunsInAVMWithoutContainerResources(t *testing.T) {
	class, err := runner.LookupClass("macos")
	if err != nil {
		t.Fatalf("LookupClass(%q): %v", "macos", err)
	}
	if want := (runner.Class{Name: "macos", Backend: runner.BackendMacOS, Size: "medium"}); class != want || runner.MacOS() != want {
		t.Fatalf("LookupClass(%q) = %+v and MacOS() = %+v, want %+v", "macos", class, runner.MacOS(), want)
	}
}

func TestAllReturnsACopy(t *testing.T) {
	runner.Classes()[0].CPUs = 99
	if got := runner.Classes()[0].CPUs; got != 1 {
		t.Fatalf("a caller changed the xsmall class to %d CPUs", got)
	}
}

func TestLabelsNameSelfHostedTheSystemTheArchitectureAndTheSize(t *testing.T) {
	cases := []struct {
		class string
		arch  runner.Architecture
		want  []string
	}{
		{"small", runner.ARM64, []string{"self-hosted", "Linux", "ARM64", "small"}},
		{"medium", runner.ARM64, []string{"self-hosted", "Linux", "ARM64", "medium"}},
		{"xsmall-hm", runner.ARM64, []string{"self-hosted", "Linux", "ARM64", "xsmall-hm"}},
		{"large", runner.X64, []string{"self-hosted", "Linux", "X64", "large"}},
		{"macos", runner.ARM64, []string{"self-hosted", "macOS", "ARM64", "medium"}},
	}
	for _, c := range cases {
		class, err := runner.LookupClass(c.class)
		if err != nil {
			t.Fatal(err)
		}
		if got := class.Labels(c.arch); !slices.Equal(got, c.want) {
			t.Fatalf("%s.Labels(%s) = %v, want %v", c.class, c.arch, got, c.want)
		}
	}
}
