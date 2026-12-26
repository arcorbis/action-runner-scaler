package macimage_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/macimage"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

const gigabyte = 1_000_000_000

// images fakes the image operations and records them.
type images struct {
	mu       sync.Mutex
	calls    []string
	present  bool
	buildErr error
	swapErr  error
	// buildFor is how long a build takes.
	buildFor time.Duration
}

func (i *images) record(call string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.calls = append(i.calls, call)
}

func (i *images) RecoverImage(context.Context) error { i.record("recover"); return nil }

func (i *images) HasImage(context.Context) (bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.present, nil
}

func (i *images) BuildImage(ctx context.Context, inputs tart.ImageInputs) error {
	i.record("build " + inputs.XcodeBuild)
	select {
	case <-time.After(i.buildFor):
	case <-ctx.Done():
		return ctx.Err()
	}
	return i.buildErr
}

func (i *images) SwapImage(context.Context) error {
	i.record("swap")
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.swapErr == nil {
		i.present = true
	}
	return i.swapErr
}

func (i *images) count(prefix string) int {
	i.mu.Lock()
	defer i.mu.Unlock()
	count := 0
	for _, call := range i.calls {
		if strings.HasPrefix(call, prefix) {
			count++
		}
	}
	return count
}

func (i *images) recorded() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.calls)
}

// rig is a keeper over fakes. Its fields are set before start.
type rig struct {
	mu       sync.Mutex
	images   *images
	inputs   tart.ImageInputs
	inputErr error
	busy     int
	free     uint64
	slotFull bool
	held     int
	slept    time.Duration
	logs     *loggingtest.Recorder
	state    string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	return &rig{
		images: &images{present: true, buildFor: time.Hour},
		inputs: tart.ImageInputs{XcodeVersion: "27.3", XcodeBuild: "A1", BaseImage: "registry.example.test/base@sha256:" + strings.Repeat("0", 64), RunnerVersion: "v2.0.0", RunnerSHA256: strings.Repeat("1", 64)},
		free:   100 * gigabyte,
		logs:   loggingtest.New(),
		state:  filepath.Join(t.TempDir(), "state", "macos-image.json"),
	}
}

func (r *rig) set(change func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change()
}

// start runs a keeper until the returned function ends it.
func (r *rig) start(t *testing.T) (stop func()) {
	t.Helper()
	origin := time.Now()
	keeper, err := macimage.New(macimage.Config{
		Images: r.images,
		Inputs: func(context.Context) (tart.ImageInputs, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.inputs, r.inputErr
		},
		Busy:      func() int { r.mu.Lock(); defer r.mu.Unlock(); return r.busy },
		FreeBytes: func() (uint64, error) { r.mu.Lock(); defer r.mu.Unlock(); return r.free, nil },
		Reserve: func() (func(), error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.slotFull {
				return nil, errors.New("full")
			}
			r.held++
			return func() { r.set(func() { r.held-- }) }, nil
		},
		StatePath: r.state,
		Logger:    r.logs.Logger(),
		// The wall clock runs ahead of the monotonic one by the time the host slept.
		Clock: func() (time.Time, time.Duration) {
			r.mu.Lock()
			defer r.mu.Unlock()
			now := time.Now()
			return now.Round(0).Add(r.slept), now.Sub(origin)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	keeper.Recover(ctx)
	done := make(chan struct{})
	go func() { defer close(done); keeper.Run(ctx) }()
	return func() { cancel(); <-done }
}

func (r *rig) places() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held
}

// after waits for d of fake time, then for the keeper to be idle.
func after(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// events returns the image events of the log, a skip with its reason.
func (r *rig) events() []string {
	var events []string
	for _, record := range r.logs.Records() {
		event := record.Event
		if reason, ok := record.Attributes[logging.AttributeImageSkipReason]; ok {
			event += " " + reason.String()
		}
		events = append(events, event)
	}
	return events
}

func (r *rig) occurrences(event string) int {
	count := 0
	for _, got := range r.events() {
		if got == event {
			count++
		}
	}
	return count
}

func (r *rig) stored(t *testing.T) (state struct {
	Image  *tart.ImageInputs
	Failed *struct {
		Inputs tart.ImageInputs
		Count  int
	}
}) {
	t.Helper()
	content, err := os.ReadFile(r.state)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAChangedInputBuildsAndSwapsOnceTheHostWasIdleForTenMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		defer r.start(t)()
		after(10*time.Minute - time.Second)
		if got := r.images.count("build"); got != 0 {
			t.Fatalf("builds before ten idle minutes = %d, want 0", got)
		}
		after(time.Minute)
		if got := r.images.count("build"); got != 1 {
			t.Fatalf("builds after ten idle minutes = %d, want 1", got)
		}
		if got := r.places(); got != 1 {
			t.Errorf("places held during the build = %d, want 1", got)
		}
		after(time.Hour)
		if got := r.places(); got != 0 {
			t.Errorf("places held after the build = %d, want 0", got)
		}
		want := []string{"recover", "build A1", "swap"}
		if got := r.images.recorded(); !slices.Equal(got, want) {
			t.Errorf("calls = %q, want %q", got, want)
		}
		wantEvents := []string{"image.check", "image.build.started", "image.build.succeeded", "image.swapped"}
		if got := r.events(); !slices.Equal(got, wantEvents) {
			t.Errorf("events = %q, want %q", got, wantEvents)
		}
		r.logs.CheckAll(t)
		if got := r.stored(t).Image; got == nil || *got != r.inputs {
			t.Errorf("stored image = %+v, want %+v", got, r.inputs)
		}
	})
}

func TestUnchangedInputsBuildNothingUntilOneChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		stop := r.start(t)
		after(2 * time.Hour)
		stop()
		// A new run reads the state file of the last one.
		defer r.start(t)()
		after(13 * time.Hour)
		if got := r.images.count("build"); got != 1 {
			t.Fatalf("builds with unchanged inputs = %d, want 1", got)
		}
		r.set(func() { r.inputs.XcodeBuild = "A2" })
		after(6*time.Hour + time.Minute)
		if got := r.images.count("build A2"); got != 1 {
			t.Errorf("builds after the change = %d, want 1", got)
		}
	})
}

func TestAMissingImageIsBuiltAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		defer r.start(t)()
		after(2 * time.Hour)
		r.images.mu.Lock()
		r.images.present = false
		r.images.mu.Unlock()
		after(6 * time.Hour)
		if got := r.images.count("build"); got != 2 {
			t.Errorf("builds = %d, want 2", got)
		}
	})
}

func TestABusyRunnerHoldsTheBuildBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.busy = 1
		defer r.start(t)()
		after(time.Hour)
		if got := r.images.count("build"); got != 0 {
			t.Fatalf("builds while busy = %d, want 0", got)
		}
		if got := r.occurrences("image.build.skipped busy"); got != 1 {
			t.Errorf("busy skips = %d, want 1", got)
		}
		r.set(func() { r.busy = 0 })
		after(9 * time.Minute)
		if got := r.images.count("build"); got != 0 {
			t.Fatalf("builds after nine idle minutes = %d, want 0", got)
		}
		after(2 * time.Minute)
		if got := r.images.count("build"); got != 1 {
			t.Errorf("builds after the idle time = %d, want 1", got)
		}
		r.logs.CheckAll(t)
	})
}

func TestAFullMacOSClassHoldsTheBuildBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.slotFull = true
		defer r.start(t)()
		after(time.Hour)
		if got := r.images.count("build"); got != 0 {
			t.Fatalf("builds without a place = %d, want 0", got)
		}
		r.set(func() { r.slotFull = false })
		after(time.Minute)
		if got := r.images.count("build"); got != 1 {
			t.Errorf("builds with a place = %d, want 1", got)
		}
		if got := r.occurrences("image.build.skipped busy"); got != 1 {
			t.Errorf("busy skips = %d, want 1", got)
		}
	})
}

func TestTooLittleDiskSkipsTheBuildUntilTheNextCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.free = 80*gigabyte - 1
		defer r.start(t)()
		after(time.Hour)
		if got := r.images.count("build"); got != 0 {
			t.Fatalf("builds with too little disk = %d, want 0", got)
		}
		if got := r.occurrences("image.build.skipped disk"); got != 1 {
			t.Errorf("disk skips = %d, want 1", got)
		}
		r.logs.CheckAll(t)
		r.set(func() { r.free = 80 * gigabyte })
		after(time.Hour)
		if got := r.images.count("build"); got != 0 {
			t.Fatalf("builds before the next check = %d, want 0", got)
		}
		after(5 * time.Hour)
		if got := r.images.count("build"); got != 1 {
			t.Errorf("builds after the next check = %d, want 1", got)
		}
	})
}

func TestThreeFailuresStopTheRetriesUntilAnInputChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.images.buildErr = &tart.StepError{Step: "provision", Err: errors.New("canary")}
		stop := r.start(t)
		after(2 * time.Hour)
		if got := r.images.count("build"); got != 1 {
			t.Fatalf("builds before the next check = %d, want 1", got)
		}
		after(17 * time.Hour)
		if got := r.images.count("build"); got != 3 {
			t.Fatalf("builds after four checks = %d, want 3", got)
		}
		stop()
		defer r.start(t)()
		after(2 * time.Hour)
		if got := r.images.count("build"); got != 3 {
			t.Fatalf("builds after a restart = %d, want 3", got)
		}
		if got := r.occurrences("image.build.skipped failures"); got < 1 {
			t.Errorf("failure skips = %d, want at least 1", got)
		}
		if got := r.images.count("swap"); got != 0 {
			t.Errorf("swaps = %d, want 0", got)
		}
		r.logs.CheckAll(t, "canary")
		r.set(func() { r.inputs.RunnerVersion = "v2.0.1" })
		after(6 * time.Hour)
		if got := r.images.count("build"); got != 4 {
			t.Errorf("builds after a change = %d, want 4", got)
		}
		if got := r.stored(t).Failed.Count; got != 1 {
			t.Errorf("failures of the new inputs = %d, want 1", got)
		}
	})
}

func TestAFailedSwapCountsAsAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.images.swapErr = errors.New("canary")
		defer r.start(t)()
		after(2 * time.Hour)
		state := r.stored(t)
		if state.Image != nil || state.Failed == nil || state.Failed.Count != 1 {
			t.Errorf("state = %+v, want no image and one failure", state)
		}
		if got := r.occurrences("image.swapped"); got != 0 {
			t.Errorf("swapped events = %d, want 0", got)
		}
	})
}

func TestABuildCutByASleepIsNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.images.buildErr = errors.New("canary")
		defer r.start(t)()
		after(30 * time.Minute)
		r.set(func() { r.slept = 2 * time.Minute })
		after(time.Hour)
		if got := r.occurrences("image.build.failed"); got != 1 {
			t.Fatalf("failures logged = %d, want 1", got)
		}
		if _, err := os.Stat(r.state); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("state file: %v, want none", err)
		}
	})
}

func TestAStopDuringABuildIsNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		stop := r.start(t)
		after(30 * time.Minute)
		stop()
		if _, err := os.Stat(r.state); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("state file: %v, want none", err)
		}
	})
}

func TestABuildThatHangsEndsAfterThreeHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.images.buildFor = 24 * time.Hour
		defer r.start(t)()
		after(3*time.Hour + 20*time.Minute)
		if got := r.occurrences("image.build.failed"); got != 1 {
			t.Errorf("failures logged = %d, want 1", got)
		}
	})
}

func TestTheInputsAreReadAgainBeforeTheBuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		defer r.start(t)()
		after(time.Minute)
		r.set(func() { r.inputs.XcodeBuild = "A2" })
		after(time.Hour)
		if got := r.images.count("build A2"); got != 1 {
			t.Errorf("builds of the new inputs = %d, want 1", got)
		}
	})
}

func TestUnreadableInputsBuildNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.inputErr = errors.New("canary")
		defer r.start(t)()
		after(time.Hour)
		if got := r.images.count("build"); got != 0 {
			t.Errorf("builds = %d, want 0", got)
		}
		r.logs.CheckAll(t, "canary")
		r.set(func() { r.inputErr = nil })
		after(6 * time.Hour)
		if got := r.images.count("build"); got != 1 {
			t.Errorf("builds after a good read = %d, want 1", got)
		}
	})
}

func TestTheNextCheckFollowsTheWallClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		defer r.start(t)()
		after(time.Hour * 2)
		r.set(func() { r.inputs.XcodeBuild, r.slept = "A2", 4*time.Hour })
		after(time.Hour)
		if got := r.images.count("build A2"); got != 1 {
			t.Errorf("builds after a sleep past the check = %d, want 1", got)
		}
	})
}

func TestANewKeeperNeedsEveryField(t *testing.T) {
	if _, err := macimage.New(macimage.Config{}); err == nil {
		t.Error("New accepted an empty configuration")
	}
}
