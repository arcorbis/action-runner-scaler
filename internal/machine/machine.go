package machine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

// runningState is the State the machine reports while it runs.
const runningState = "running"

// Commands runs the podman binary and returns its standard output. *podman.Runtime satisfies it.
type Commands interface {
	Output(ctx context.Context, args ...string) (string, error)
}

// Machine wraps a runtime: the podman machine runs while a container runs, and stops after an idle delay with none.
type Machine struct {
	// Logger receives one record per machine start and stop, and per failure. Nil discards them.
	Logger *slog.Logger

	name      string
	idleDelay time.Duration
	commands  Commands
	inner     scaler.Runtime

	// mu guards every field below, and serializes the inspect, start and stop commands.
	mu sync.Mutex
	// containers is the number of containers counted from Run and Wait that have not ended.
	containers int
	timer      *time.Timer
	// generation changes whenever the idle timer is armed or cancelled, so that a timer already fired never stops a machine in use.
	generation uint64
}

var _ scaler.Runtime = (*Machine)(nil)

// New returns a machine wrapper for the podman machine of that name, or an error naming the invalid input.
func New(name string, idleDelay time.Duration, commands Commands, inner scaler.Runtime) (*Machine, error) {
	switch {
	case name == "":
		return nil, errors.New("machine name is missing")
	case idleDelay <= 0:
		return nil, fmt.Errorf("idle delay is %s, want more than zero", idleDelay)
	case commands == nil:
		return nil, errors.New("Commands is missing")
	case inner == nil:
		return nil, errors.New("inner runtime is missing")
	}
	return &Machine{name: name, idleDelay: idleDelay, commands: commands, inner: inner}, nil
}

// Run ensures the machine runs, then runs the container. The container counts until it exits.
func (m *Machine) Run(ctx context.Context, invocation containerspec.Invocation) (<-chan struct{}, error) {
	if err := m.acquire(ctx); err != nil {
		return nil, err
	}
	exited, err := m.inner.Run(ctx, invocation)
	if err != nil {
		m.release()
		return nil, err
	}
	m.releaseOnClose(exited)
	return exited, nil
}

// Wait ensures the machine runs, then watches the container. The container counts until the channel closes.
func (m *Machine) Wait(ctx context.Context, name string) (<-chan struct{}, error) {
	if err := m.acquire(ctx); err != nil {
		return nil, err
	}
	gone, err := m.inner.Wait(ctx, name)
	if err != nil {
		m.release()
		return nil, err
	}
	m.releaseOnClose(gone)
	return gone, nil
}

// Stop ensures the machine runs, then removes the container.
func (m *Machine) Stop(ctx context.Context, name string) error {
	if err := m.ensureIdleBound(ctx); err != nil {
		return err
	}
	return m.inner.Stop(ctx, name)
}

// List ensures the machine runs, then lists the containers of the class.
func (m *Machine) List(ctx context.Context, class sizeclass.Name) ([]string, error) {
	if err := m.ensureIdleBound(ctx); err != nil {
		return nil, err
	}
	return m.inner.List(ctx, class)
}

// CPUSet ensures the machine runs, then reads the CPUs of the container.
func (m *Machine) CPUSet(ctx context.Context, name string) ([]int, error) {
	if err := m.ensureIdleBound(ctx); err != nil {
		return nil, err
	}
	return m.inner.CPUSet(ctx, name)
}

// HostCPUs ensures the machine runs, then reads its number of CPUs.
func (m *Machine) HostCPUs(ctx context.Context) (int, error) {
	if err := m.ensureIdleBound(ctx); err != nil {
		return 0, err
	}
	return m.inner.HostCPUs(ctx)
}

// acquire ensures the machine runs and counts one container, so that no idle timer stops it before the container exists.
func (m *Machine) acquire(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensure(ctx); err != nil {
		return err
	}
	m.cancelTimer()
	m.containers++
	return nil
}

// ensureIdleBound ensures the machine runs for a call that holds no container: with none counted, the idle delay applies.
func (m *Machine) ensureIdleBound(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensure(ctx); err != nil {
		return err
	}
	if m.containers == 0 && m.timer == nil {
		m.armTimer()
	}
	return nil
}

// release uncounts one container and arms the idle timer when none is left.
func (m *Machine) release() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.containers--
	if m.containers == 0 {
		m.armTimer()
	}
}

// releaseOnClose uncounts a container when done closes.
func (m *Machine) releaseOnClose(done <-chan struct{}) {
	go func() {
		<-done
		m.release()
	}()
}

// ensure starts the machine unless it runs. The caller holds mu.
func (m *Machine) ensure(ctx context.Context) error {
	state, err := m.commands.Output(ctx, "machine", "inspect", "--format", "{{.State}}", m.name)
	if err != nil {
		return fmt.Errorf("inspect podman machine %s: %w", m.name, err)
	}
	if strings.TrimSpace(state) == runningState {
		return nil
	}
	if _, err := m.commands.Output(ctx, "machine", "start", m.name); err != nil {
		return fmt.Errorf("start podman machine %s: %w", m.name, err)
	}
	m.logger().Info("podman machine started", slog.String("machine", m.name))
	return nil
}

// armTimer starts the idle timer. The caller holds mu.
func (m *Machine) armTimer() {
	m.cancelTimer()
	generation := m.generation
	m.timer = time.AfterFunc(m.idleDelay, func() { m.expire(generation) })
}

// cancelTimer stops the idle timer and invalidates one that already fired. The caller holds mu.
func (m *Machine) cancelTimer() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.generation++
}

// expire stops the machine when the timer of that generation is still the current one, no container is counted
// and `podman ps` lists no container of any kind.
func (m *Machine) expire(generation uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation || m.containers != 0 {
		return
	}
	m.timer = nil
	// The machine is shared: a container of another service keeps it running.
	foreign, err := m.commands.Output(context.Background(), "ps", "--quiet")
	if err != nil {
		m.logger().Error("list podman containers failed, machine kept", slog.String("machine", m.name), slog.Any("error", err))
		return
	}
	if strings.TrimSpace(foreign) != "" {
		m.logger().Info("podman machine kept: a container runs", slog.String("machine", m.name))
		return
	}
	// A shutdown never interrupts the stop: the machine would stay up for nothing.
	if _, err := m.commands.Output(context.Background(), "machine", "stop", m.name); err != nil {
		m.logger().Error("stop podman machine failed", slog.String("machine", m.name), slog.Any("error", err))
		return
	}
	m.logger().Info("podman machine stopped", slog.String("machine", m.name))
}

func (m *Machine) logger() *slog.Logger {
	if m.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return m.Logger
}
