package capacity

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

// hostCPUs leaves 31 usable CPUs, more than any test of places needs.
const hostCPUs = 32

func mustFree(t *testing.T, p *Pool, class sizeclass.Name) int {
	t.Helper()
	free, err := p.Free(class)
	if err != nil {
		t.Fatalf("Free(%q): %v", class, err)
	}
	return free
}

func mustAcquire(t *testing.T, p *Pool, class sizeclass.Name) func() {
	t.Helper()
	_, release, err := p.TryAcquire(class)
	if err != nil {
		t.Fatalf("TryAcquire(%q): %v", class, err)
	}
	return release
}

func TestNewRejectsAnInvalidLimit(t *testing.T) {
	cases := []struct {
		name   string
		limits map[sizeclass.Name]int
		want   string
	}{
		{"nil map", nil, "empty"},
		{"empty map", map[sizeclass.Name]int{}, "empty"},
		{"unknown class", map[sizeclass.Name]int{"huge": 1}, "huge"},
		{"zero maximum", map[sizeclass.Name]int{"small": 0}, "small"},
		{"negative maximum", map[sizeclass.Name]int{"medium": -2}, "medium"},
		{"one bad class among good ones", map[sizeclass.Name]int{"small": 1, "large": 0}, "large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := New(c.limits, hostCPUs)
			if err == nil {
				t.Fatalf("New(%v) accepted the limits", c.limits)
			}
			if p != nil {
				t.Fatalf("New(%v) returned a pool with an error", c.limits)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("New(%v) error = %q, want one containing %q", c.limits, err, c.want)
			}
		})
	}
}

func TestNewCopiesTheMap(t *testing.T) {
	limits := map[sizeclass.Name]int{"small": 2}
	p, err := New(limits, hostCPUs)
	if err != nil {
		t.Fatal(err)
	}
	limits["small"] = 9
	limits["large"] = 1
	delete(limits, "small")

	if got := mustFree(t, p, "small"); got != 2 {
		t.Fatalf("Free(small) = %d after the caller changed the map, want 2", got)
	}
	if _, err := p.Free("large"); err == nil {
		t.Fatal("a class added by the caller after New is served")
	}
}

func TestFreeFollowsAcquireAndRelease(t *testing.T) {
	p, err := New(map[sizeclass.Name]int{"small": 3}, hostCPUs)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustFree(t, p, "small"); got != 3 {
		t.Fatalf("Free at start = %d, want 3", got)
	}
	var releases []func()
	for want := 2; want >= 0; want-- {
		releases = append(releases, mustAcquire(t, p, "small"))
		if got := mustFree(t, p, "small"); got != want {
			t.Fatalf("Free after acquire = %d, want %d", got, want)
		}
	}
	for want := 1; want <= 3; want++ {
		releases[want-1]()
		if got := mustFree(t, p, "small"); got != want {
			t.Fatalf("Free after release = %d, want %d", got, want)
		}
	}
}

func TestTryAcquireOnAFullClassFailsWithErrFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 2}, hostCPUs)
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")
		mustAcquire(t, p, "small")

		for range 5 {
			_, release, err := p.TryAcquire("small")
			if !errors.Is(err, ErrFull) {
				t.Fatalf("TryAcquire error = %v, want one wrapping ErrFull", err)
			}
			if !strings.Contains(err.Error(), "small") {
				t.Fatalf("TryAcquire error = %q, want one naming the class", err)
			}
			if release != nil {
				t.Fatal("TryAcquire returned a release function with an error")
			}
			if got := mustFree(t, p, "small"); got != 0 {
				t.Fatalf("Free = %d, want 0", got)
			}
		}
	})
}

func TestTryAcquireSucceedsAgainAfterARelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 1}, hostCPUs)
		if err != nil {
			t.Fatal(err)
		}
		release := mustAcquire(t, p, "small")
		if _, _, err := p.TryAcquire("small"); !errors.Is(err, ErrFull) {
			t.Fatalf("TryAcquire error = %v, want one wrapping ErrFull", err)
		}
		release()
		if got := mustFree(t, p, "small"); got != 1 {
			t.Fatalf("Free = %d after the release, want 1", got)
		}
		mustAcquire(t, p, "small")
		if got := mustFree(t, p, "small"); got != 0 {
			t.Fatalf("Free = %d after the second acquire, want 0", got)
		}
	})
}

func TestTryAcquireReturnsAtOnceOnAFullClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 1}, hostCPUs)
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")

		returned := false
		go func() {
			_, _, _ = p.TryAcquire("small")
			returned = true
		}()
		synctest.Wait()
		if !returned {
			t.Fatal("TryAcquire waited on a full class")
		}
	})
}

func TestAFullClassDoesNotAffectAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 1, "large": 1}, hostCPUs)
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")

		if _, _, err := p.TryAcquire("small"); !errors.Is(err, ErrFull) {
			t.Fatalf("TryAcquire(small) error = %v, want one wrapping ErrFull", err)
		}
		mustAcquire(t, p, "large")
		if got := mustFree(t, p, "large"); got != 0 {
			t.Fatalf("Free(large) = %d, want 0", got)
		}
		if got := mustFree(t, p, "small"); got != 0 {
			t.Fatalf("Free(small) = %d, want 0", got)
		}
	})
}

func TestReleaseTwiceFreesOnePlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 2}, hostCPUs)
		if err != nil {
			t.Fatal(err)
		}
		first := mustAcquire(t, p, "small")
		mustAcquire(t, p, "small")

		first()
		first()
		first()
		if got := mustFree(t, p, "small"); got != 1 {
			t.Fatalf("Free = %d after one place was released three times, want 1", got)
		}
	})
}

func TestReleaseTwiceNeverRaisesFreeAboveTheMaximum(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 1}, hostCPUs)
		if err != nil {
			t.Fatal(err)
		}
		release := mustAcquire(t, p, "small")
		release()
		release()
		if got := mustFree(t, p, "small"); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
	})
}

func TestAClassAbsentFromTheMapIsNotServed(t *testing.T) {
	p, err := New(map[sizeclass.Name]int{"small": 1}, hostCPUs)
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []sizeclass.Name{"large", "huge"} {
		_, release, err := p.TryAcquire(class)
		if err == nil || !strings.Contains(err.Error(), string(class)) {
			t.Fatalf("TryAcquire(%q) error = %v, want one naming the class", class, err)
		}
		if errors.Is(err, ErrFull) {
			t.Fatalf("TryAcquire(%q) error = %v, want a not-served error, not ErrFull", class, err)
		}
		if release != nil {
			t.Fatalf("TryAcquire(%q) returned a release function with an error", class)
		}
		if _, err := p.Free(class); err == nil || !strings.Contains(err.Error(), string(class)) {
			t.Fatalf("Free(%q) error = %v, want one naming the class", class, err)
		}
	}
}

func TestConcurrentTryAcquireTakesExactlyTheMaximum(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const maximum, callers = 7, 100
		p, err := New(map[sizeclass.Name]int{"medium": maximum}, hostCPUs)
		if err != nil {
			t.Fatal(err)
		}
		var taken, full atomic.Int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, _, err := p.TryAcquire("medium")
				switch {
				case err == nil:
					taken.Add(1)
				case errors.Is(err, ErrFull):
					full.Add(1)
				default:
					t.Errorf("TryAcquire: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := taken.Load(); got != maximum {
			t.Fatalf("%d callers took a place, want %d", got, maximum)
		}
		if got := full.Load(); got != callers-maximum {
			t.Fatalf("%d callers were refused, want %d", got, callers-maximum)
		}
		if got := mustFree(t, p, "medium"); got != 0 {
			t.Fatalf("Free = %d, want 0", got)
		}
	})
}

func newPool(t *testing.T, limits map[sizeclass.Name]int, cpus int) *Pool {
	t.Helper()
	p, err := New(limits, cpus)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func mustTake(t *testing.T, p *Pool, class sizeclass.Name) ([]int, func()) {
	t.Helper()
	cpus, release, err := p.TryAcquire(class)
	if err != nil {
		t.Fatalf("TryAcquire(%q): %v", class, err)
	}
	return cpus, release
}

func TestNewRejectsClassesThatDoNotFitTheUsableCPUs(t *testing.T) {
	cases := []struct {
		name   string
		limits map[sizeclass.Name]int
		cpus   int
		want   []string
	}{
		{"one CPU is reserved", map[sizeclass.Name]int{"small": 6}, 6, []string{"6", "5"}},
		{"sum over classes", map[sizeclass.Name]int{"small": 2, "medium": 2}, 8, []string{"8", "7"}},
		{"one CPU host", map[sizeclass.Name]int{"small": 1}, 1, []string{"at least 2"}},
		{"zero CPU host", map[sizeclass.Name]int{"small": 1}, 0, []string{"at least 2"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := New(c.limits, c.cpus)
			if err == nil || p != nil {
				t.Fatalf("New(%v, %d) = %v, %v, want an error", c.limits, c.cpus, p, err)
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %q, want one containing %q", err, want)
				}
			}
		})
	}
}

func TestNewAcceptsClassesThatFillTheUsableCPUs(t *testing.T) {
	if _, err := New(map[sizeclass.Name]int{"small": 5}, 6); err != nil {
		t.Fatalf("5 small runners on 6 CPUs: %v", err)
	}
	if _, err := New(map[sizeclass.Name]int{"small": 1, "medium": 1}, 5); err != nil {
		t.Fatalf("small and medium on 5 CPUs: %v", err)
	}
}

func TestTryAcquireTakesTheLowestFreeCPUs(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 2, "medium": 1}, 8)
	got, _ := mustTake(t, p, "small")
	if !slices.Equal(got, []int{0}) {
		t.Fatalf("first small = %v, want [0]", got)
	}
	got, _ = mustTake(t, p, "medium")
	if !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("medium = %v, want [1 2 3]", got)
	}
	got, _ = mustTake(t, p, "small")
	if !slices.Equal(got, []int{4}) {
		t.Fatalf("second small = %v, want [4]", got)
	}
}

func TestTryAcquireReusesNonContiguousCPUsAfterARelease(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 3, "medium": 1}, 10)
	_, releaseA := mustTake(t, p, "small") // 0
	mustTake(t, p, "small")                // 1
	_, releaseC := mustTake(t, p, "small") // 2
	releaseA()
	releaseC()
	got, _ := mustTake(t, p, "medium")
	if !slices.Equal(got, []int{0, 2, 3}) {
		t.Fatalf("medium = %v, want [0 2 3]", got)
	}
}

func TestTryAcquireIsFullOnCPUsWhilePlacesRemain(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 2, "medium": 1}, 6)
	// New guarantees the classes fit, so the CPUs are made scarce by hand: only CPUs 0 and 1 stay free.
	for _, cpu := range []int{2, 3, 4} {
		p.held[cpu] = true
	}
	cpus, release, err := p.TryAcquire("medium")
	if !errors.Is(err, ErrFull) {
		t.Fatalf("TryAcquire(medium) error = %v, want one wrapping ErrFull", err)
	}
	if cpus != nil || release != nil {
		t.Fatal("TryAcquire returned a place with an error")
	}
	if got := mustFree(t, p, "medium"); got != 1 {
		t.Fatalf("Free(medium) = %d, want 1: a refused acquire holds a place", got)
	}
	if p.held[0] || p.held[1] {
		t.Fatal("a refused acquire holds CPUs")
	}
}

func TestTryAcquireIsFullOnPlacesWhileCPUsRemain(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 1}, 8)
	mustTake(t, p, "small")
	if _, _, err := p.TryAcquire("small"); !errors.Is(err, ErrFull) {
		t.Fatalf("error = %v, want one wrapping ErrFull", err)
	}
}

func TestReleaseFreesThePlaceAndTheCPUsOnce(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 2}, 4)
	first, releaseFirst := mustTake(t, p, "small")
	mustTake(t, p, "small")
	releaseFirst()
	got, _, err := p.TryAcquireCPUs("small", first)
	if err != nil {
		t.Fatalf("TryAcquireCPUs after release: %v", err)
	}
	_ = got
	// A second release of the first place must not free the CPU the adopter now holds.
	releaseFirst()
	if _, _, err := p.TryAcquire("small"); !errors.Is(err, ErrFull) {
		t.Fatalf("error = %v, want ErrFull: the second release freed a taken place", err)
	}
}

func TestTryAcquireCPUsTakesExactlyThoseCPUs(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 1, "medium": 1}, 8)
	got, release, err := p.TryAcquireCPUs("medium", []int{5, 1, 3})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int{1, 3, 5}) {
		t.Fatalf("CPUs = %v, want [1 3 5]", got)
	}
	if free := mustFree(t, p, "medium"); free != 0 {
		t.Fatalf("Free(medium) = %d, want 0", free)
	}
	cpus, _ := mustTake(t, p, "small")
	if !slices.Equal(cpus, []int{0}) {
		t.Fatalf("small = %v, want [0]", cpus)
	}
	release()
	if free := mustFree(t, p, "medium"); free != 1 {
		t.Fatalf("Free(medium) = %d after release, want 1", free)
	}
	cpus, _ = mustTake(t, p, "medium")
	if !slices.Equal(cpus, []int{1, 2, 3}) {
		t.Fatalf("medium after release = %v, want [1 2 3]", cpus)
	}
}

func TestTryAcquireCPUsFailures(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 2, "medium": 1}, 6)
	mustTake(t, p, "small") // CPU 0
	cases := []struct {
		name  string
		class sizeclass.Name
		cpus  []int
		full  bool
	}{
		{"taken CPU", "small", []int{0}, true},
		{"taken CPU in a list", "medium", []int{0, 1, 2}, true},
		{"out of range", "small", []int{5}, false},
		{"negative", "small", []int{-1}, false},
		{"too few", "medium", []int{1, 2}, false},
		{"too many", "small", []int{1, 2}, false},
		{"empty", "small", nil, false},
		{"duplicate", "medium", []int{1, 1, 2}, false},
		{"class not served", "large", []int{1, 2, 3, 4}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cpus, release, err := p.TryAcquireCPUs(c.class, c.cpus)
			if err == nil {
				t.Fatalf("TryAcquireCPUs(%q, %v) succeeded", c.class, c.cpus)
			}
			if errors.Is(err, ErrFull) != c.full {
				t.Fatalf("error = %v, ErrFull = %v, want %v", err, errors.Is(err, ErrFull), c.full)
			}
			if cpus != nil || release != nil {
				t.Fatal("a place came with the error")
			}
		})
	}
	// Nothing leaked: one small place and CPUs 1..5 stay free.
	if free := mustFree(t, p, "small"); free != 1 {
		t.Fatalf("Free(small) = %d, want 1", free)
	}
	if got, _ := mustTake(t, p, "medium"); !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("medium = %v, want [1 2 3]", got)
	}
}

func TestTryAcquireCPUsOnAFullClassIsFull(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 1}, 6)
	mustTake(t, p, "small")
	if _, _, err := p.TryAcquireCPUs("small", []int{3}); !errors.Is(err, ErrFull) {
		t.Fatalf("error = %v, want one wrapping ErrFull", err)
	}
}

func TestReleaseIgnoresAChangeOfTheReturnedCPUs(t *testing.T) {
	p := newPool(t, map[sizeclass.Name]int{"small": 2}, 6)
	got, release := mustTake(t, p, "small")
	got[0] = 4
	release()
	next, _ := mustTake(t, p, "small")
	if !slices.Equal(next, []int{0}) {
		t.Fatalf("small after the release = %v, want [0]", next)
	}
}

func TestValidateLimitsChecksTheClassesWithoutAHost(t *testing.T) {
	if err := ValidateLimits(map[sizeclass.Name]int{"small": 1000}); err != nil {
		t.Fatalf("ValidateLimits of a valid map: %v", err)
	}
	for _, limits := range []map[sizeclass.Name]int{nil, {"huge": 1}, {"small": 0}} {
		if err := ValidateLimits(limits); err == nil {
			t.Errorf("ValidateLimits(%v) accepted the limits", limits)
		}
	}
}
