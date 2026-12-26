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
		{"xsmall-xhm", 1, 6144},
		{"small", 2, 4096},
		{"small-hm", 2, 6144},
		{"medium", 3, 6144},
		{"medium-hm", 3, 8192},
		{"large-lm", 4, 6144},
		{"large", 4, 8192},
		{"large-hm", 4, 12288},
		{"xlarge", 6, 12288},
		{"image", 2, 2048},
		{"e2e", 3, 3072},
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
		"xsmall": 256, "xsmall-hm": 256, "xsmall-xhm": 256, "small": 512, "small-hm": 512, "medium": 1024, "medium-hm": 1024,
		"large-lm": 2048, "large": 2048, "large-hm": 2048, "xlarge": 2048, "image": 512, "e2e": 1024,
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

func TestAllListsTheClassesFromTheSmallestToTheLargestThenTheClassesThatRunPodman(t *testing.T) {
	var names []runner.ClassName
	for _, class := range runner.Classes() {
		names = append(names, class.Name)
	}
	want := []runner.ClassName{"xsmall", "xsmall-hm", "xsmall-xhm", "small", "small-hm", "medium", "medium-hm", "large-lm", "large", "large-hm", "xlarge", "image", "e2e"}
	if !slices.Equal(names, want) {
		t.Fatalf("Classes() names = %v, want %v", names, want)
	}
}

func TestASizeHasTwoGiBPerCPUAndASuffixMovesItsMemoryAlongTheSizes(t *testing.T) {
	measured := map[runner.ClassName]int{"image": 2048, "e2e": 3072}
	steps := map[string]int{runner.LowMemorySuffix: -1, runner.HighMemorySuffix: 1, runner.ExtraHighMemorySuffix: 2}
	var sizes []runner.Class
	for _, class := range runner.Classes() {
		if _, ok := measured[class.Name]; !ok && !strings.Contains(string(class.Name), "-") {
			sizes = append(sizes, class)
		}
	}
	for _, class := range runner.Classes() {
		if class.MemoryMiB%1024 != 0 {
			t.Errorf("%s memory = %d MiB, not whole GiB", class.Name, class.MemoryMiB)
		}
		want, isMeasured := measured[class.Name]
		if !isMeasured {
			base, suffix, _ := strings.Cut(string(class.Name), "-")
			i := slices.IndexFunc(sizes, func(size runner.Class) bool { return string(size.Name) == base })
			if i < 0 {
				t.Fatalf("%s has no size", class.Name)
			}
			step := 0
			if suffix != "" {
				var ok bool
				if step, ok = steps["-"+suffix]; !ok {
					t.Fatalf("%s has an unknown suffix", class.Name)
				}
			}
			if i+step < 0 || i+step >= len(sizes) {
				t.Fatalf("%s has no size to take its memory from", class.Name)
			}
			if class.CPUs != sizes[i].CPUs || class.ShmMiB != sizes[i].ShmMiB {
				t.Errorf("%s = %+v, want the CPUs and shared memory of %+v", class.Name, class, sizes[i])
			}
			want = min(2048*sizes[i+step].CPUs, max(1, step+1)*2048*class.CPUs)
			if step < 0 || suffix == strings.TrimPrefix(runner.ExtraHighMemorySuffix, "-") {
				want = 2048 * sizes[i+step].CPUs
			}
		}
		if class.MemoryMiB != want {
			t.Errorf("%s memory = %d MiB, want %d", class.Name, class.MemoryMiB, want)
		}
	}
}

func TestOnlyTheImageAndE2EClassesRunPodman(t *testing.T) {
	for _, class := range append(runner.Classes(), runner.MacOS()) {
		if want := class.Name == "image" || class.Name == "e2e"; class.BuildsImages != want {
			t.Errorf("%s builds images = %t, want %t", class.Name, class.BuildsImages, want)
		}
		if want := class.Name == "e2e"; class.StartsContainers != want {
			t.Errorf("%s starts containers = %t, want %t", class.Name, class.StartsContainers, want)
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
		{"image", runner.X64, []string{"self-hosted", "Linux", "X64", "image"}},
		{"e2e", runner.X64, []string{"self-hosted", "Linux", "X64", "e2e"}},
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
