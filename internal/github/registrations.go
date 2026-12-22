package github

import (
	"context"
	"errors"
	"fmt"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// Runners issues the just-in-time configuration of a runner, finds a runner by name and removes one. Client satisfies it.
type Runners interface {
	GenerateJitRunnerConfig(ctx context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error)
	GetRunnerByName(ctx context.Context, name string) (*scaleset.RunnerReference, error)
	RemoveRunner(ctx context.Context, runnerID int64) error
}

// Registrations registers the runners of one scale set and removes them.
type Registrations struct {
	runners    Runners
	scaleSetID int
}

var _ scaler.Registrations = (*Registrations)(nil)

// NewRegistrations returns the registrations of the scale set, or an error when the runners are missing or the scale set ID is below 1.
func NewRegistrations(runners Runners, scaleSetID int) (*Registrations, error) {
	if runners == nil {
		return nil, errors.New("the runner service is missing")
	}
	if scaleSetID < 1 {
		return nil, fmt.Errorf("scale set ID is %d, want at least 1", scaleSetID)
	}
	return &Registrations{runners: runners, scaleSetID: scaleSetID}, nil
}

// JITConfig returns the encoded configuration of the runner name, or an empty string when the service issued none.
func (r *Registrations) JITConfig(ctx context.Context, name string) (string, error) {
	config, err := r.runners.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name}, r.scaleSetID)
	if err != nil {
		return "", err
	}
	if config == nil {
		return "", nil
	}
	return config.EncodedJITConfig, nil
}

// Remove reports whether GitHub deregistered the runner. A busy runner returns false; a missing runner returns false and
// scaler.ErrNotRegistered.
// A runner from another scale set is an error.
func (r *Registrations) Remove(ctx context.Context, name string) (bool, error) {
	found, err := r.runners.GetRunnerByName(ctx, name)
	if err != nil {
		return false, fmt.Errorf("find the runner: %w", err)
	}
	if found == nil {
		return false, scaler.ErrNotRegistered
	}
	if found.RunnerScaleSetID != r.scaleSetID {
		return false, fmt.Errorf("the runner belongs to scale set %d, not %d", found.RunnerScaleSetID, r.scaleSetID)
	}
	if err := r.runners.RemoveRunner(ctx, int64(found.ID)); err != nil {
		if errors.Is(err, scaleset.JobStillRunningError) {
			return false, nil
		}
		return false, fmt.Errorf("remove the runner: %w", err)
	}
	return true, nil
}
