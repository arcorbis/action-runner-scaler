package podman

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ClockLag reads the machine clock and returns how far it is behind the host.
func (m *Machine) ClockLag(ctx context.Context, host time.Time) (time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.commands.Output(ctx, "machine", "inspect", "--format", "{{.State}}", m.name)
	if err != nil {
		return 0, fmt.Errorf("inspect podman machine %s: %w", m.name, err)
	}
	switch strings.TrimSpace(state) {
	case stoppedState:
		return 0, nil
	case runningState:
	default:
		return 0, fmt.Errorf("podman machine %s is %s", m.name, strings.TrimSpace(state))
	}
	output, err := m.commands.Output(ctx, "machine", "ssh", m.name, "date", "-u", "+%Y-%m-%dT%H:%M:%SZ")
	if err != nil {
		return 0, fmt.Errorf("read podman machine clock: %w", err)
	}
	clock, err := time.Parse(time.RFC3339, strings.TrimSpace(output))
	if err != nil {
		return 0, fmt.Errorf("parse podman machine clock: %w", err)
	}
	return host.Sub(clock), nil
}

// Restart restarts the machine only when it has no counted containers.
func (m *Machine) Restart(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.containers != 0 {
		return fmt.Errorf("restart podman machine %s: %d containers remain", m.name, m.containers)
	}
	state, err := m.commands.Output(ctx, "machine", "inspect", "--format", "{{.State}}", m.name)
	if err != nil {
		return fmt.Errorf("inspect podman machine %s: %w", m.name, err)
	}
	switch strings.TrimSpace(state) {
	case runningState:
		limited, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		foreign, err := m.commands.Output(limited, "ps", "--quiet")
		if err != nil {
			return fmt.Errorf("list podman containers: %w", err)
		}
		if strings.TrimSpace(foreign) != "" {
			return fmt.Errorf("restart podman machine %s: other containers remain", m.name)
		}
		m.cancelTimer()
		if _, err := m.commands.Output(ctx, "machine", "stop", m.name); err != nil {
			return fmt.Errorf("stop podman machine %s: %w", m.name, err)
		}
	case stoppedState:
		m.cancelTimer()
	default:
		return fmt.Errorf("podman machine %s is %s", m.name, strings.TrimSpace(state))
	}
	m.stopLeftovers(ctx)
	if _, err := m.commands.Output(ctx, "machine", "start", m.name); err != nil {
		return fmt.Errorf("start podman machine %s: %w", m.name, err)
	}
	m.armTimer()
	return nil
}

// RecoverLost starts a machine found stopped while containers are counted, and kills one that no longer answers.
func (m *Machine) RecoverLost(ctx context.Context) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.commands.Output(ctx, "machine", "inspect", "--format", "{{.State}}", m.name)
	if err != nil {
		return false, fmt.Errorf("inspect podman machine %s: %w", m.name, err)
	}
	if strings.TrimSpace(state) == runningState {
		return false, m.probe(ctx)
	}
	m.silentProbes = 0
	if m.containers == 0 || strings.TrimSpace(state) != stoppedState {
		return false, nil
	}
	m.stopLeftovers(ctx)
	if _, err := m.commands.Output(ctx, "machine", "start", m.name); err != nil {
		return true, fmt.Errorf("start podman machine %s: %w", m.name, err)
	}
	return true, nil
}
