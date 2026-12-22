package github_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/github/githubtest"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

const jitSentinel = "sentinel-jit-0f3a9c71"

func TestNewRegistrationsRejectsMissingRunnersOrAScaleSetIDBelowOne(t *testing.T) {
	if _, err := github.NewRegistrations(nil, 7); err == nil {
		t.Error("NewRegistrations accepted missing runners")
	}
	for _, id := range []int{0, -3} {
		configs, err := github.NewRegistrations(&githubtest.Runners{}, id)
		if err == nil || configs != nil {
			t.Errorf("NewRegistrations accepted scale set ID %d", id)
			continue
		}
		if !strings.Contains(err.Error(), "scale set ID") {
			t.Errorf("error %q does not name the scale set ID", err)
		}
	}
}

func TestJITConfigAsksForTheNameInItsScaleSet(t *testing.T) {
	generator := &githubtest.Runners{JIT: jitSentinel}
	configs, err := github.NewRegistrations(generator, 7)
	if err != nil {
		t.Fatal(err)
	}
	got, err := configs.JITConfig(context.Background(), "mac-mini-small-aaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if got != jitSentinel {
		t.Errorf("JITConfig = %q, want the encoded configuration", got)
	}
	if names := generator.Names(); !slices.Equal(names, []string{"mac-mini-small-aaaaaaaa"}) {
		t.Errorf("names = %q, want the runner name", names)
	}
	if ids := generator.ScaleSetIDs(); !slices.Equal(ids, []int{7}) {
		t.Errorf("scale set IDs = %v, want [7]", ids)
	}
}

func TestJITConfigIsEmptyWhenTheServiceIssuedNone(t *testing.T) {
	configs, err := github.NewRegistrations(&githubtest.Runners{NilConfig: true}, 7)
	if err != nil {
		t.Fatal(err)
	}
	got, err := configs.JITConfig(context.Background(), "mac-mini-small-aaaaaaaa")
	if err != nil || got != "" {
		t.Fatalf("JITConfig = %q, %v, want an empty configuration and no error", got, err)
	}
}

func TestJITConfigReturnsTheServiceError(t *testing.T) {
	generator := &githubtest.Runners{Err: errors.New("configuration refused")}
	configs, err := github.NewRegistrations(generator, 7)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := configs.JITConfig(context.Background(), "mac-mini-small-aaaaaaaa"); !errors.Is(err, generator.Err) {
		t.Fatalf("JITConfig error = %v, want the service error", err)
	}
}

const runnerName = "mac-mini-small-aaaaaaaa"

func newRegistrations(t *testing.T, runners *githubtest.Runners) *github.Registrations {
	t.Helper()
	registrations, err := github.NewRegistrations(runners, 7)
	if err != nil {
		t.Fatal(err)
	}
	return registrations
}

func TestRemoveDeletesTheRunnerOfTheNameInItsScaleSet(t *testing.T) {
	runners := &githubtest.Runners{Found: &scaleset.RunnerReference{ID: 41, Name: runnerName, RunnerScaleSetID: 7}}
	removed, err := newRegistrations(t, runners).Remove(context.Background(), runnerName)
	if err != nil || !removed {
		t.Fatalf("Remove = %v, %v, want true and no error", removed, err)
	}
	if got := runners.Looked(); !slices.Equal(got, []string{runnerName}) {
		t.Errorf("looked up %q, want the runner name", got)
	}
	if got := runners.Removed(); !slices.Equal(got, []int64{41}) {
		t.Errorf("removed IDs %v, want [41]", got)
	}
}

func TestRemoveReportsWhenGitHubHoldsNoRunnerOfTheName(t *testing.T) {
	runners := &githubtest.Runners{}
	removed, err := newRegistrations(t, runners).Remove(context.Background(), runnerName)
	if !errors.Is(err, scaler.ErrNotRegistered) || removed {
		t.Fatalf("Remove = %v, %v, want false and ErrNotRegistered", removed, err)
	}
	if got := runners.Removed(); len(got) != 0 {
		t.Errorf("removed IDs %v, want none", got)
	}
}

func TestRemoveRefusesARunnerOfAnotherScaleSet(t *testing.T) {
	runners := &githubtest.Runners{Found: &scaleset.RunnerReference{ID: 41, Name: runnerName, RunnerScaleSetID: 8}}
	removed, err := newRegistrations(t, runners).Remove(context.Background(), runnerName)
	if err == nil || removed {
		t.Fatalf("Remove = %v, %v, want false and an error", removed, err)
	}
	if got := runners.Removed(); len(got) != 0 {
		t.Errorf("removed IDs %v, want none", got)
	}
}

func TestRemoveReturnsTheLookupError(t *testing.T) {
	runners := &githubtest.Runners{FindErr: errors.New("lookup refused"), Found: &scaleset.RunnerReference{ID: 41, RunnerScaleSetID: 7}}
	removed, err := newRegistrations(t, runners).Remove(context.Background(), runnerName)
	if !errors.Is(err, runners.FindErr) || removed {
		t.Fatalf("Remove = %v, %v, want false and the lookup error", removed, err)
	}
	if got := runners.Removed(); len(got) != 0 {
		t.Errorf("removed IDs %v, want none", got)
	}
}

func TestRemoveReturnsTheRemovalError(t *testing.T) {
	runners := &githubtest.Runners{Found: &scaleset.RunnerReference{ID: 41, RunnerScaleSetID: 7}, RemoveErr: errors.New("removal refused")}
	removed, err := newRegistrations(t, runners).Remove(context.Background(), runnerName)
	if !errors.Is(err, runners.RemoveErr) || removed {
		t.Fatalf("Remove = %v, %v, want false and the removal error", removed, err)
	}
}
