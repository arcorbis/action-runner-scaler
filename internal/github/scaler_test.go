package github_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/github/githubtest"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

const jitSentinel = "sentinel-jit-0f3a9c71"

var _ listener.Scaler = github.Messages{}

// recordingScaler records each message it is handed and returns err.
type recordingScaler struct {
	messages []scaler.Message
	err      error
}

func (s *recordingScaler) Scale(_ context.Context, message scaler.Message) error {
	s.messages = append(s.messages, message)
	return s.err
}

func TestTranslateKeepsTheJobsTheStartsAndTheAssignedCount(t *testing.T) {
	message := &scaleset.RunnerScaleSetMessage{
		MessageID:  9,
		Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 4, TotalAvailableJobs: 2},
		JobAvailableMessages: []*scaleset.JobAvailable{
			{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 11}},
			nil,
			{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 12}},
		},
		JobStartedMessages: []*scaleset.JobStarted{{RunnerName: "mac-mini-small-aaaaaaaa"}, nil},
	}
	got := github.Translate(message)
	if !slices.Equal(got.Available, []int64{11, 12}) {
		t.Errorf("Available = %v, want [11 12]", got.Available)
	}
	if !slices.Equal(got.Started, []string{"mac-mini-small-aaaaaaaa"}) {
		t.Errorf("Started = %q, want [mac-mini-small-aaaaaaaa]", got.Started)
	}
	if got.Assigned == nil || *got.Assigned != 4 {
		t.Errorf("Assigned = %v, want 4", got.Assigned)
	}
}

func TestTranslateReportsNothingForAMessageWithoutContent(t *testing.T) {
	for _, message := range []*scaleset.RunnerScaleSetMessage{nil, {MessageID: 3}} {
		if got := github.Translate(message); !reflect.DeepEqual(got, scaler.Message{}) {
			t.Errorf("Translate(%v) = %+v, want the zero message", message, got)
		}
	}
}

func TestMessagesHandsTheTranslatedMessageToTheScaler(t *testing.T) {
	core := &recordingScaler{err: errors.New("scale refused")}
	message := &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 2}}
	err := github.Messages{Scaler: core}.Scale(context.Background(), message)
	if !errors.Is(err, core.err) {
		t.Fatalf("Scale error = %v, want the scaler's", err)
	}
	if len(core.messages) != 1 || !reflect.DeepEqual(core.messages[0], github.Translate(message)) {
		t.Fatalf("messages = %+v, want the translation of the one message", core.messages)
	}
}

func TestNewJITConfigsRejectsAMissingGeneratorOrAScaleSetIDBelowOne(t *testing.T) {
	if _, err := github.NewJITConfigs(nil, 7); err == nil {
		t.Error("NewJITConfigs accepted a missing generator")
	}
	for _, id := range []int{0, -3} {
		configs, err := github.NewJITConfigs(&githubtest.Configs{}, id)
		if err == nil || configs != nil {
			t.Errorf("NewJITConfigs accepted scale set ID %d", id)
			continue
		}
		if !strings.Contains(err.Error(), "scale set ID") {
			t.Errorf("error %q does not name the scale set ID", err)
		}
	}
}

func TestJITConfigAsksForTheNameInItsScaleSet(t *testing.T) {
	generator := &githubtest.Configs{JIT: jitSentinel}
	configs, err := github.NewJITConfigs(generator, 7)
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
	configs, err := github.NewJITConfigs(&githubtest.Configs{NilConfig: true}, 7)
	if err != nil {
		t.Fatal(err)
	}
	got, err := configs.JITConfig(context.Background(), "mac-mini-small-aaaaaaaa")
	if err != nil || got != "" {
		t.Fatalf("JITConfig = %q, %v, want an empty configuration and no error", got, err)
	}
}

func TestJITConfigReturnsTheServiceError(t *testing.T) {
	generator := &githubtest.Configs{Err: errors.New("configuration refused")}
	configs, err := github.NewJITConfigs(generator, 7)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := configs.JITConfig(context.Background(), "mac-mini-small-aaaaaaaa"); !errors.Is(err, generator.Err) {
		t.Fatalf("JITConfig error = %v, want the service error", err)
	}
}
