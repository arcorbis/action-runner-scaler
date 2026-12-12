package runner_test

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

func mustFree(t *testing.T, p *runner.Pool, class runner.ClassName) int {
	t.Helper()
	free, err := p.Free(class)
	if err != nil {
		t.Fatalf("Free(%q): %v", class, err)
	}
	return free
}

func mustAcquire(t *testing.T, p *runner.Pool, class runner.ClassName) func() {
	t.Helper()
	release, err := p.TryAcquire(class)
	if err != nil {
		t.Fatalf("TryAcquire(%q): %v", class, err)
	}
	return release
}

func TestNewRejectsAnInvalidLimit(t *testing.T) {
	cases := []struct {
		name   string
		limits map[runner.ClassName]int
		want   string
	}{
		{"nil map", nil, "empty"},
		{"empty map", map[runner.ClassName]int{}, "empty"},
		{"unknown class", map[runner.ClassName]int{"huge": 1}, "huge"},
		{"zero maximum", map[runner.ClassName]int{"small": 0}, "small"},
		{"negative maximum", map[runner.ClassName]int{"medium": -2}, "medium"},
		{"one bad class among good ones", map[runner.ClassName]int{"small": 1, "large": 0}, "large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := runner.NewPool(c.limits)
			if err == nil {
				t.Fatalf("NewPool(%v) accepted the limits", c.limits)
			}
			if p != nil {
				t.Fatalf("NewPool(%v) returned a pool with an error", c.limits)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("NewPool(%v) error = %q, want one containing %q", c.limits, err, c.want)
			}
		})
	}
}

func TestNewCopiesTheMap(t *testing.T) {
	limits := map[runner.ClassName]int{"small": 2}
	p, err := runner.NewPool(limits)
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
	p, err := runner.NewPool(map[runner.ClassName]int{"small": 3})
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
		p, err := runner.NewPool(map[runner.ClassName]int{"small": 2})
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")
		mustAcquire(t, p, "small")

		for range 5 {
			release, err := p.TryAcquire("small")
			if !errors.Is(err, runner.ErrFull) {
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
		p, err := runner.NewPool(map[runner.ClassName]int{"small": 1})
		if err != nil {
			t.Fatal(err)
		}
		release := mustAcquire(t, p, "small")
		if _, err := p.TryAcquire("small"); !errors.Is(err, runner.ErrFull) {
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
		p, err := runner.NewPool(map[runner.ClassName]int{"small": 1})
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")

		returned := false
		go func() {
			_, _ = p.TryAcquire("small")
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
		p, err := runner.NewPool(map[runner.ClassName]int{"small": 1, "large": 1})
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")

		if _, err := p.TryAcquire("small"); !errors.Is(err, runner.ErrFull) {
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
		p, err := runner.NewPool(map[runner.ClassName]int{"small": 2})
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
		p, err := runner.NewPool(map[runner.ClassName]int{"small": 1})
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
	p, err := runner.NewPool(map[runner.ClassName]int{"small": 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []runner.ClassName{"large", "huge"} {
		release, err := p.TryAcquire(class)
		if err == nil || !strings.Contains(err.Error(), string(class)) {
			t.Fatalf("TryAcquire(%q) error = %v, want one naming the class", class, err)
		}
		if errors.Is(err, runner.ErrFull) {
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
		p, err := runner.NewPool(map[runner.ClassName]int{"medium": maximum})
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
				_, err := p.TryAcquire("medium")
				switch {
				case err == nil:
					taken.Add(1)
				case errors.Is(err, runner.ErrFull):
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
