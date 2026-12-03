package capacity

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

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
	release, err := p.Acquire(context.Background(), class)
	if err != nil {
		t.Fatalf("Acquire(%q): %v", class, err)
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
			p, err := New(c.limits)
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
	p, err := New(limits)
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
	p, err := New(map[sizeclass.Name]int{"small": 3})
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

func TestAcquireBlocksAtTheLimitUntilARelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 1})
		if err != nil {
			t.Fatal(err)
		}
		release := mustAcquire(t, p, "small")

		returned := false
		var second func()
		go func() {
			second, _ = p.Acquire(context.Background(), "small")
			returned = true
		}()
		synctest.Wait()
		if returned {
			t.Fatal("Acquire returned at the limit")
		}

		release()
		synctest.Wait()
		if !returned {
			t.Fatal("Acquire still blocked after a release")
		}
		if second == nil {
			t.Fatal("Acquire returned no release function")
		}
		if got := mustFree(t, p, "small"); got != 0 {
			t.Fatalf("Free = %d, want 0 after the waiter took the place", got)
		}
	})
}

func TestAcquireWithATimedOutContextFailsAndKeepsFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 1})
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")

		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		release, err := p.Acquire(ctx, "small")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Acquire error = %v, want one wrapping context.DeadlineExceeded", err)
		}
		if !strings.Contains(err.Error(), "small") {
			t.Fatalf("Acquire error = %q, want one naming the class", err)
		}
		if release != nil {
			t.Fatal("Acquire returned a release function with an error")
		}
		if got := mustFree(t, p, "small"); got != 0 {
			t.Fatalf("Free = %d, want 0", got)
		}
	})
}

func TestAcquireRefusesACancelledContextEvenWithAFreePlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 2})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		for range 20 {
			release, err := p.Acquire(ctx, "small")
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Acquire error = %v, want one wrapping context.Canceled", err)
			}
			if !strings.Contains(err.Error(), "small") {
				t.Fatalf("Acquire error = %q, want one naming the class", err)
			}
			if release != nil {
				t.Fatal("Acquire returned a release function with an error")
			}
		}
		if got := mustFree(t, p, "small"); got != 2 {
			t.Fatalf("Free = %d, want 2", got)
		}
	})
}

func TestAFullClassDoesNotBlockAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := New(map[sizeclass.Name]int{"small": 1, "large": 1})
		if err != nil {
			t.Fatal(err)
		}
		mustAcquire(t, p, "small")

		returned := false
		go func() {
			if _, err := p.Acquire(context.Background(), "large"); err != nil {
				t.Errorf("Acquire(large): %v", err)
			}
			returned = true
		}()
		synctest.Wait()
		if !returned {
			t.Fatal("a full small class blocked the large class")
		}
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
		p, err := New(map[sizeclass.Name]int{"small": 2})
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
		p, err := New(map[sizeclass.Name]int{"small": 1})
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
	p, err := New(map[sizeclass.Name]int{"small": 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []sizeclass.Name{"large", "huge"} {
		if _, err := p.Acquire(context.Background(), class); err == nil || !strings.Contains(err.Error(), string(class)) {
			t.Fatalf("Acquire(%q) error = %v, want one naming the class", class, err)
		}
		if _, err := p.Free(class); err == nil || !strings.Contains(err.Error(), string(class)) {
			t.Fatalf("Free(%q) error = %v, want one naming the class", class, err)
		}
	}
}

func TestAbsentClassIsRefusedBeforeTheContextIsRead(t *testing.T) {
	p, err := New(map[sizeclass.Name]int{"small": 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = p.Acquire(ctx, "large")
	if err == nil || !strings.Contains(err.Error(), "large") {
		t.Fatalf("Acquire error = %v, want one naming the class", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("Acquire error = %v, want the class refused before the context is read", err)
	}
}
