// Package macimage keeps the macOS runner image at the current Xcode, base image and GitHub runner.
package macimage

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

const (
	// checkInterval is the time between two comparisons of the inputs with the image in service.
	checkInterval = 6 * time.Hour
	// idleBeforeBuild is how long no runner is busy before a build starts.
	idleBeforeBuild = 10 * time.Minute
	// sample is the time between two counts of the busy runners.
	sample = 15 * time.Second
	// buildTimeout ends a build that hangs.
	buildTimeout = 3 * time.Hour
	// minFreeBytes is the free disk that a build needs.
	minFreeBytes = 80_000_000_000
	// maxFailures is the number of failed builds of the same inputs after which no build of them starts.
	maxFailures = 3
	// sleepGap is the lead of the wall clock over the monotonic clock that shows a sleep of the host.
	sleepGap = time.Minute
)

// Images builds and swaps the image. *tart.Builder satisfies it.
type Images interface {
	// RecoverImage repairs what an interrupted build or swap left.
	RecoverImage(ctx context.Context) error
	// HasImage reports whether the image in service exists.
	HasImage(ctx context.Context) (bool, error)
	// BuildImage builds and verifies a candidate. A failure leaves no candidate.
	BuildImage(ctx context.Context, inputs tart.ImageInputs) error
	// SwapImage puts the candidate in service.
	SwapImage(ctx context.Context) error
}

// Config holds what a Keeper needs. Every field is required.
type Config struct {
	Images Images
	// Inputs returns what the image is built from now.
	Inputs func(ctx context.Context) (tart.ImageInputs, error)
	// Busy returns the number of busy runners of every class.
	Busy func() int
	// FreeBytes returns the free disk of the host.
	FreeBytes func() (uint64, error)
	// Reserve takes the place of the macOS VM of a build, and returns the function that gives it back.
	Reserve func() (release func(), err error)
	// StatePath is the absolute path of the state file.
	StatePath string
	Logger    *slog.Logger
	// Clock returns the wall clock, and the monotonic time since a fixed origin.
	Clock func() (time.Time, time.Duration)
}

// Keeper rebuilds the image when one of its inputs changes.
type Keeper struct {
	config Config

	// pending is true from a check that found a change to the build or the skip of it.
	pending bool
	// waited is true once the wait for a place was logged.
	waited    bool
	lastCheck time.Time
	lastBusy  time.Duration
}

// state is the content of the state file.
type state struct {
	// Image holds the inputs of the image in service.
	Image *tart.ImageInputs `json:"image,omitempty"`
	// Failed counts the failed builds of one set of inputs.
	Failed *failure `json:"failed,omitempty"`
}

type failure struct {
	Inputs tart.ImageInputs `json:"inputs"`
	Count  int              `json:"count"`
	// Error is the failure of the last build, with the end of the error output of its command.
	Error string `json:"error"`
}

// New returns a keeper, or an error when a field is missing.
func New(config Config) (*Keeper, error) {
	if config.Images == nil || config.Inputs == nil || config.Busy == nil || config.FreeBytes == nil ||
		config.Reserve == nil || config.Logger == nil || config.Clock == nil || !filepath.IsAbs(config.StatePath) {
		return nil, errors.New("the image keeper misses a field")
	}
	return &Keeper{config: config}, nil
}

// Recover repairs what an interrupted build or swap left. It comes before the first runner of the macos class.
func (k *Keeper) Recover(ctx context.Context) {
	if err := k.config.Images.RecoverImage(ctx); err != nil {
		k.checkFailed(ctx, err)
	}
}

// Run checks the inputs at once and every checkInterval, and builds while the host is idle, until ctx ends.
func (k *Keeper) Run(ctx context.Context) {
	_, k.lastBusy = k.config.Clock()
	ticker := time.NewTicker(sample)
	defer ticker.Stop()
	for ctx.Err() == nil {
		k.tick(ctx)
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (k *Keeper) tick(ctx context.Context) {
	wall, elapsed := k.config.Clock()
	busy := k.config.Busy()
	if busy > 0 {
		k.lastBusy = elapsed
	}
	if k.lastCheck.IsZero() || wall.Sub(k.lastCheck) >= checkInterval {
		k.lastCheck = wall
		k.check(ctx, busy)
	}
	if k.pending && elapsed-k.lastBusy >= idleBeforeBuild {
		k.build(ctx)
	}
}

// check compares the inputs with the image in service.
func (k *Keeper) check(ctx context.Context, busy int) {
	k.pending, k.waited = false, false
	inputs, changed, err := k.changed(ctx)
	if err != nil {
		k.checkFailed(ctx, err)
		return
	}
	k.config.Logger.Info("image inputs checked", append(describe(logging.EventImageCheck, inputs),
		slog.Bool(logging.AttributeImageChanged, changed))...)
	if !changed || k.givenUp(ctx, inputs) {
		return
	}
	k.pending = true
	if busy > 0 {
		k.skipped(logging.ImageSkipBusy)
		k.waited = true
	}
}

// changed returns the current inputs, and whether the image in service was built from other ones or is missing.
func (k *Keeper) changed(ctx context.Context) (tart.ImageInputs, bool, error) {
	inputs, err := k.config.Inputs(ctx)
	if err != nil {
		return inputs, false, err
	}
	present, err := k.config.Images.HasImage(ctx)
	if err != nil {
		return inputs, false, err
	}
	served := k.load(ctx).Image
	return inputs, !present || served == nil || *served != inputs, nil
}

// givenUp reports, and logs, inputs that failed too often.
func (k *Keeper) givenUp(ctx context.Context, inputs tart.ImageInputs) bool {
	failed := k.load(ctx).Failed
	if failed == nil || failed.Inputs != inputs || failed.Count < maxFailures {
		return false
	}
	k.skipped(logging.ImageSkipFailures)
	return true
}

func (k *Keeper) build(ctx context.Context) {
	// The inputs may have changed while the build waited for an idle host.
	inputs, changed, err := k.changed(ctx)
	if err != nil {
		k.pending = false
		k.checkFailed(ctx, err)
		return
	}
	if !changed || k.givenUp(ctx, inputs) {
		k.pending = false
		return
	}
	free, err := k.config.FreeBytes()
	if err != nil {
		k.pending = false
		k.checkFailed(ctx, err)
		return
	}
	if free < minFreeBytes {
		k.pending = false
		k.skipped(logging.ImageSkipDisk)
		return
	}
	release, err := k.config.Reserve()
	if err != nil {
		if !k.waited {
			k.skipped(logging.ImageSkipBusy)
			k.waited = true
		}
		return
	}
	defer release()
	k.pending = false
	k.replace(ctx, inputs)
}

// replace builds the image of the inputs and puts it in service. A failure that a stop of the scaler or a sleep of
// the host caused is not counted.
func (k *Keeper) replace(ctx context.Context, inputs tart.ImageInputs) {
	k.config.Logger.Info("image build started", describe(logging.EventImageBuildStarted, inputs)...)
	startWall, start := k.config.Clock()
	buildCtx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	err := k.config.Images.BuildImage(buildCtx, inputs)
	if err == nil {
		_, end := k.config.Clock()
		k.config.Logger.Info("image build succeeded", append(describe(logging.EventImageBuildSucceeded, inputs),
			logging.Seconds(logging.AttributeImageBuildDuration, end-start))...)
		if err = k.config.Images.SwapImage(buildCtx); err == nil {
			k.config.Logger.Info("image swapped", describe(logging.EventImageSwapped, inputs)...)
			k.save(ctx, state{Image: &inputs})
			return
		}
	}
	endWall, end := k.config.Clock()
	k.config.Logger.Error("image build failed", append(describe(logging.EventImageBuildFailed, inputs), logging.Error(err))...)
	if ctx.Err() != nil || endWall.Sub(startWall)-(end-start) > sleepGap {
		return
	}
	stored := k.load(ctx)
	count := 1
	if stored.Failed != nil && stored.Failed.Inputs == inputs {
		count = stored.Failed.Count + 1
	}
	stored.Failed = &failure{Inputs: inputs, Count: count, Error: err.Error()}
	k.save(ctx, stored)
}

// load reads the state file. A missing file is an empty state, as is one that cannot be read, which is logged.
func (k *Keeper) load(ctx context.Context) state {
	var stored state
	content, err := os.ReadFile(k.config.StatePath)
	if errors.Is(err, fs.ErrNotExist) {
		return stored
	}
	if err == nil {
		err = json.Unmarshal(content, &stored)
	}
	if err != nil {
		k.checkFailed(ctx, err)
		return state{}
	}
	return stored
}

// save replaces the state file in one rename. A failure is logged.
func (k *Keeper) save(ctx context.Context, stored state) {
	content, err := json.Marshal(stored)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(k.config.StatePath), 0o700)
	}
	temporary := k.config.StatePath + ".tmp"
	if err == nil {
		err = os.WriteFile(temporary, content, 0o600)
	}
	if err == nil {
		err = os.Rename(temporary, k.config.StatePath)
	}
	if err != nil {
		k.checkFailed(ctx, err)
	}
}

// checkFailed logs what kept the keeper from comparing the inputs or keeping its state. The end of ctx is no failure.
func (k *Keeper) checkFailed(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	k.config.Logger.Warn("image check failed", logging.Event(logging.EventImageCheck), logging.Error(err))
}

func (k *Keeper) skipped(reason string) {
	k.config.Logger.Warn("image build skipped", logging.Event(logging.EventImageBuildSkipped),
		slog.String(logging.AttributeImageSkipReason, reason))
}

// describe returns the event and the inputs of a record.
func describe(event string, inputs tart.ImageInputs) []any {
	return []any{
		logging.Event(event),
		slog.String(logging.AttributeImageXcodeVersion, inputs.XcodeVersion),
		slog.String(logging.AttributeImageXcodeBuild, inputs.XcodeBuild),
		slog.String(logging.AttributeImageRunnerVersion, inputs.RunnerVersion),
	}
}
