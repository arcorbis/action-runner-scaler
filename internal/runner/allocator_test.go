package runner_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// mac is the capacity of a Mac whose Podman machine gives the runners 6 CPUs and 9 GiB.
var mac = runner.Capacity{CPUs: 6, MemoryGiB: 9}

func newAllocator(t *testing.T, capacity runner.Capacity, classes ...runner.ClassName) *runner.Allocator {
	t.Helper()
	a, err := runner.NewAllocator(runner.AllocatorConfig{Capacity: capacity, Classes: classes})
	if err != nil {
		t.Fatalf("NewAllocator(%+v, %v): %v", capacity, classes, err)
	}
	return a
}

func grant(t *testing.T, a *runner.Allocator, class runner.ClassName) func() {
	t.Helper()
	release, err := a.TryAcquire(class)
	if err != nil {
		t.Fatalf("TryAcquire(%q): %v", class, err)
	}
	return release
}

func refuse(t *testing.T, a *runner.Allocator, class runner.ClassName) {
	t.Helper()
	release, err := a.TryAcquire(class)
	if err == nil {
		release()
		t.Fatalf("TryAcquire(%q) granted a runner, want a refusal", class)
	}
	if !errors.Is(err, runner.ErrFull) {
		t.Fatalf("TryAcquire(%q) error = %v, want one wrapping ErrFull", class, err)
	}
}

func free(t *testing.T, a *runner.Allocator, class runner.ClassName) int {
	t.Helper()
	n, err := a.Free(class)
	if err != nil {
		t.Fatalf("Free(%q): %v", class, err)
	}
	return n
}

func TestNewAllocatorRefusesAnInvalidConfiguration(t *testing.T) {
	cases := []struct {
		name     string
		capacity runner.Capacity
		classes  []runner.ClassName
		want     string
	}{
		{"no class", mac, nil, "no class"},
		{"unknown class", mac, []runner.ClassName{"huge"}, "huge"},
		{"macos class", mac, []runner.ClassName{"macos"}, "macos backend"},
		{"class listed twice", mac, []runner.ClassName{"small", "xsmall", "small"}, "small"},
		{"no CPU", runner.Capacity{MemoryGiB: 8}, []runner.ClassName{"xsmall"}, "0 CPUs, want at least 1"},
		{"no memory", runner.Capacity{CPUs: 4}, []runner.ClassName{"xsmall"}, "0 GiB of memory, want at least 1"},
		{"class with too many CPUs", mac, []runner.ClassName{"xsmall", "xlarge"}, "xlarge"},
		{"class with too much memory", mac, []runner.ClassName{"large-hm"}, "large-hm"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, err := runner.NewAllocator(runner.AllocatorConfig{Capacity: c.capacity, Classes: c.classes})
			if err == nil || a != nil {
				t.Fatalf("NewAllocator(%+v, %v) = %v, %v, want an error", c.capacity, c.classes, a, err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("NewAllocator error = %q, want one containing %q", err, c.want)
			}
		})
	}
}

func TestHoldsIsTheNumberOfRunnersOfTheClassAloneInTheCapacity(t *testing.T) {
	cases := map[runner.ClassName]int{"xsmall": 4, "xsmall-hm": 2, "small": 2, "medium": 1, "medium-hm": 1, "large-hm": 0, "xlarge": 0}
	for name, want := range cases {
		class, err := runner.LookupClass(string(name))
		if err != nil {
			t.Fatal(err)
		}
		if got := mac.Holds(class); got != want {
			t.Errorf("Holds(%s) = %d, want %d", name, got, want)
		}
	}
}

func TestRoomCountsTheRunnersOfTheClassAndThoseThatStillFit(t *testing.T) {
	a := newAllocator(t, runner.Capacity{CPUs: 8, MemoryGiB: 14}, "small", "medium")
	room := func(class runner.ClassName) [2]int {
		running, free := a.Room(class)
		return [2]int{running, free}
	}
	if got := room("small"); got != [2]int{0, 3} {
		t.Errorf("Room(small) of an empty host = %v, want 0 running and 3 free", got)
	}
	first, second := grant(t, a, "medium"), grant(t, a, "medium")
	if got := room("medium"); got != [2]int{2, 0} {
		t.Errorf("Room(medium) with two medium = %v, want 2 running and 0 free", got)
	}
	if got := room("small"); got != [2]int{0, 0} {
		t.Errorf("Room(small) with two medium = %v, want no runner and no room", got)
	}
	adopted, err := a.Adopt("small")
	if err != nil {
		t.Fatalf("Adopt(small): %v", err)
	}
	if got := room("small"); got[0] != 1 {
		t.Errorf("Room(small) after an adoption = %v, want 1 running", got)
	}
	first()
	first()
	second()
	adopted()
	if got := room("medium"); got[0] != 0 {
		t.Errorf("Room(medium) after both exits = %v, want 0 running", got)
	}
	if running, free := a.Room("macos"); running != 0 || free != 0 {
		t.Errorf("Room of an unserved class = %d, %d, want none", running, free)
	}
}

func TestFreeCountsTheRunnersOfTheClassInTheBudgetLeft(t *testing.T) {
	a := newAllocator(t, mac, "xsmall", "small", "medium")
	if got := free(t, a, "xsmall"); got != 4 {
		t.Fatalf("Free(xsmall) = %d on an empty budget, want 4", got)
	}
	a.Want("small", 1)
	release := grant(t, a, "small")
	if got := free(t, a, "xsmall"); got != 2 {
		t.Fatalf("Free(xsmall) = %d with a small runner, want 2", got)
	}
	if got := free(t, a, "medium"); got != 0 {
		t.Fatalf("Free(medium) = %d with a small runner, want 0", got)
	}
	release()
	release()
	if got := free(t, a, "xsmall"); got != 4 {
		t.Fatalf("Free(xsmall) = %d after the release, called twice, want 4", got)
	}
}

func TestAnUnservedClassIsAnError(t *testing.T) {
	a := newAllocator(t, mac, "xsmall")
	if _, err := a.TryAcquire("small"); err == nil || errors.Is(err, runner.ErrFull) || !strings.Contains(err.Error(), "small") {
		t.Errorf("TryAcquire(small) error = %v, want one naming the class", err)
	}
	if _, err := a.Adopt("small"); err == nil || !strings.Contains(err.Error(), "small") {
		t.Errorf("Adopt(small) error = %v, want one naming the class", err)
	}
	if _, err := a.Free("small"); err == nil || !strings.Contains(err.Error(), "small") {
		t.Errorf("Free(small) error = %v, want one naming the class", err)
	}
}

func TestARunnerThatDoesNotFitIsRefused(t *testing.T) {
	a := newAllocator(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, "small", "large")
	a.Want("small", 1)
	grant(t, a, "small")
	a.Want("large", 1)
	refuse(t, a, "large")
}

func TestTheBudgetFitsSmallAndExtraSmallJobsTogether(t *testing.T) {
	a := newAllocator(t, mac, "xsmall", "small")
	a.Want("small", 1)
	a.Want("xsmall", 3)
	grant(t, a, "small")
	grant(t, a, "xsmall")
	grant(t, a, "xsmall")
	if got := free(t, a, "xsmall"); got != 0 {
		t.Fatalf("Free(xsmall) = %d with 4 CPUs and 8 GiB taken, want 0", got)
	}
	refuse(t, a, "xsmall")
}

func TestTheChoiceDoesNotFavourSmallJobs(t *testing.T) {
	a := newAllocator(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, "xsmall", "large")
	a.Want("xsmall", 3)
	a.Want("large", 1)
	refuse(t, a, "xsmall")
	grant(t, a, "large")
}

func TestWaitingRaisesTheValueOfAJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAllocator(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, "xsmall", "large")
		a.Want("xsmall", 3)
		time.Sleep(2 * time.Minute)
		a.Want("large", 1)
		refuse(t, a, "large")
		grant(t, a, "xsmall")
	})
}

func TestAnOldJobThatDoesNotFitReservesItsPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := loggingtest.New()
		a, err := runner.NewAllocator(runner.AllocatorConfig{
			Capacity: runner.Capacity{CPUs: 4, MemoryGiB: 8}, Classes: []runner.ClassName{"xsmall", "large"}, Logger: logs.Logger(),
		})
		if err != nil {
			t.Fatal(err)
		}
		a.Want("xsmall", 1)
		held := grant(t, a, "xsmall")
		a.Want("large", 1)
		time.Sleep(runner.ReservationDelay - time.Second)
		a.Want("xsmall", 1)
		grant(t, a, "xsmall")()
		time.Sleep(2 * time.Second)
		a.Want("xsmall", 1)
		refuse(t, a, "xsmall")
		refuse(t, a, "xsmall")
		reserved := logs.Events("capacity.reserved")
		if len(reserved) != 1 {
			t.Fatalf("%d capacity.reserved records, want 1: %s", len(reserved), logs)
		}
		if got := reserved[0].Attributes["runner.class"].String(); got != "large" {
			t.Errorf("capacity.reserved runner.class = %q, want large", got)
		}
		if got := reserved[0].Attributes["runner.capacity.wait.duration"].Float64(); got <= runner.ReservationDelay.Seconds() {
			t.Errorf("capacity.reserved wait = %v seconds, want more than %v", got, runner.ReservationDelay.Seconds())
		}
		held()
		grant(t, a, "large")
		a.Want("large", 0)
		if got := free(t, a, "xsmall"); got != 0 {
			t.Fatalf("Free(xsmall) = %d with the large runner, want 0", got)
		}
		logs.CheckAll(t)
	})
}

func TestAReservationEndsWhenTheJobNoLongerWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAllocator(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, "xsmall", "large")
		a.Want("xsmall", 1)
		grant(t, a, "xsmall")
		a.Want("large", 1)
		time.Sleep(runner.ReservationDelay + time.Second)
		a.Want("xsmall", 1)
		refuse(t, a, "xsmall")
		a.Want("large", 0)
		grant(t, a, "xsmall")
	})
}

func TestAFallOfTheDemandRemovesTheOldestJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAllocator(t, runner.Capacity{CPUs: 4, MemoryGiB: 8}, "xsmall", "large")
		a.Want("xsmall", 1)
		grant(t, a, "xsmall")
		a.Want("large", 1)
		time.Sleep(4 * time.Minute)
		a.Want("large", 2)
		a.Want("large", 1)
		time.Sleep(2 * time.Minute)
		a.Want("xsmall", 1)
		grant(t, a, "xsmall")
	})
}

func TestAdoptedRunnersCountBeyondTheCapacity(t *testing.T) {
	a := newAllocator(t, runner.Capacity{CPUs: 2, MemoryGiB: 4}, "xsmall", "small")
	first, err := a.Adopt("small")
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.Adopt("small")
	if err != nil {
		t.Fatalf("Adopt(small) beyond the capacity: %v", err)
	}
	a.Want("xsmall", 1)
	first()
	if got := free(t, a, "xsmall"); got != 0 {
		t.Fatalf("Free(xsmall) = %d with one adopted small runner left, want 0", got)
	}
	refuse(t, a, "xsmall")
	second()
	if got := free(t, a, "xsmall"); got != 2 {
		t.Fatalf("Free(xsmall) = %d after both releases, want 2", got)
	}
	grant(t, a, "xsmall")
}

func woken(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestAReleaseWakesEverySubscriber(t *testing.T) {
	a := newAllocator(t, mac, "xsmall", "small")
	small, stopSmall := a.Subscribe()
	defer stopSmall()
	xsmall, stopXsmall := a.Subscribe()
	a.Want("small", 1)
	first := grant(t, a, "small")
	second := grant(t, a, "small")
	woken(small)
	woken(xsmall)
	first()
	second()
	if !woken(small) || !woken(xsmall) {
		t.Fatal("a release did not wake every subscriber")
	}
	if woken(small) {
		t.Fatal("two releases left two wakes, want them merged into one")
	}
	stopXsmall()
	stopXsmall()
	grant(t, a, "xsmall")()
	if woken(xsmall) {
		t.Fatal("a stopped subscription was woken")
	}
}

func TestAChangeOfDemandWakesTheSubscribers(t *testing.T) {
	a := newAllocator(t, mac, "xsmall", "small")
	wakes, stop := a.Subscribe()
	defer stop()
	a.Want("small", 2)
	if !woken(wakes) {
		t.Fatal("a new demand woke no subscriber")
	}
	a.Want("small", 2)
	if woken(wakes) {
		t.Fatal("an unchanged demand woke a subscriber")
	}
	a.Want("small", 0)
	if !woken(wakes) {
		t.Fatal("a demand that fell woke no subscriber")
	}
}

func TestEachDecisionIsLoggedAtDebug(t *testing.T) {
	logs := loggingtest.New()
	a, err := runner.NewAllocator(runner.AllocatorConfig{Capacity: mac, Classes: []runner.ClassName{"xsmall", "small"}, Logger: logs.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	a.Want("small", 1)
	grant(t, a, "small")
	a.Want("small", 3)
	grant(t, a, "small")
	refuse(t, a, "small")
	decided := logs.Events("capacity.decided")
	if len(decided) != 3 {
		t.Fatalf("%d capacity.decided records, want 3: %s", len(decided), logs)
	}
	for i, want := range []bool{true, true, false} {
		record := decided[i]
		if record.Level != slog.LevelDebug {
			t.Errorf("decision %d level = %s, want DEBUG", i, record.Level)
		}
		if got := record.Attributes["runner.capacity.granted"].Bool(); got != want {
			t.Errorf("decision %d granted = %v, want %v", i, got, want)
		}
	}
	if got := decided[2].Attributes["runner.capacity.cpus.free"].Int64(); got != 2 {
		t.Errorf("free CPUs at the refusal = %d, want 2", got)
	}
	if got := decided[2].Attributes["runner.capacity.memory.free"].Int64(); got != 1<<30 {
		t.Errorf("free memory at the refusal = %d bytes, want 1 GiB", got)
	}
	logs.CheckAll(t)
}
