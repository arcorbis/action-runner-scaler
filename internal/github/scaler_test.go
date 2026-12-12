package github_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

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
