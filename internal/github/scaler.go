package github

import (
	"context"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

// Scaler is the core that a listener drives. *scaler.Scaler satisfies it.
type Scaler interface {
	Scale(ctx context.Context, message scaler.Message) error
}

// Messages hands each message of a listener to a scaler, as a scaler.Message.
type Messages struct {
	Scaler Scaler
}

var _ listener.Scaler = Messages{}

// Scale translates the message and hands it to the scaler.
func (m Messages) Scale(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	return m.Scaler.Scale(ctx, Translate(message))
}

// Translate returns the scaler.Message of a listener message. A nil message, and a nil job inside one, report nothing.
func Translate(message *scaleset.RunnerScaleSetMessage) scaler.Message {
	var translated scaler.Message
	if message == nil {
		return translated
	}
	for _, job := range message.JobAvailableMessages {
		if job != nil {
			translated.Available = append(translated.Available, job.RunnerRequestID)
		}
	}
	for _, job := range message.JobStartedMessages {
		if job != nil {
			translated.Started = append(translated.Started, job.RunnerName)
		}
	}
	if message.Statistics != nil {
		assigned := message.Statistics.TotalAssignedJobs
		translated.Assigned = &assigned
	}
	return translated
}
