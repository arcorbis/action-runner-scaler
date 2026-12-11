package github

import (
	"context"
	"errors"
	"fmt"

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

// JITGenerator issues the just-in-time configuration of one runner. Client satisfies it.
type JITGenerator interface {
	GenerateJitRunnerConfig(ctx context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error)
}

// JITConfigs issues the just-in-time configurations of the runners of one scale set.
type JITConfigs struct {
	generator  JITGenerator
	scaleSetID int
}

var _ scaler.Configs = (*JITConfigs)(nil)

// NewJITConfigs returns the configurations of the scale set, or an error when the generator is missing or the scale set ID is below 1.
func NewJITConfigs(generator JITGenerator, scaleSetID int) (*JITConfigs, error) {
	if generator == nil {
		return nil, errors.New("the JIT configuration generator is missing")
	}
	if scaleSetID < 1 {
		return nil, fmt.Errorf("scale set ID is %d, want at least 1", scaleSetID)
	}
	return &JITConfigs{generator: generator, scaleSetID: scaleSetID}, nil
}

// JITConfig returns the encoded configuration of the runner name, or an empty string when the service issued none.
func (c *JITConfigs) JITConfig(ctx context.Context, name string) (string, error) {
	config, err := c.generator.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name}, c.scaleSetID)
	if err != nil {
		return "", err
	}
	if config == nil {
		return "", nil
	}
	return config.EncodedJITConfig, nil
}
