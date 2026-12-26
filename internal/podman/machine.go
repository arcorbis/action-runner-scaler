package podman

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// runningState is the State the machine reports while it runs.
const runningState = "running"

// stoppedState is the State the machine reports while it does not run and no start is in progress.
const stoppedState = "stopped"

// Commands runs the podman binary and returns its standard output. *Runtime satisfies it.
type Commands interface {
	Output(ctx context.Context, args ...string) (string, error)
}

// Machine wraps a runtime: the podman machine runs while a container runs, and stops after an idle delay with none.
type Machine struct {
	// Logger receives one record per machine start and stop, and per failure. Nil discards them.
	Logger *slog.Logger
	// Metrics counts each failure of the idle stop. Nil counts nothing.
	Metrics Recorder
	// Processes finds and ends the network helpers of an earlier start. Nil leaves them.
	Processes Processes

	name      string
	idleDelay time.Duration
	commands  Commands
	inner     runner.Runtime

	// mu guards every field below, and serializes the inspect, start and stop commands.
	mu sync.Mutex
	// containers is the number of containers counted from Run and Wait that have not ended.
	containers int
	// silentProbes is the number of probes in a row that the machine did not answer.
	silentProbes int
	timer        *time.Timer
	// generation changes whenever the idle timer is armed or cancelled, so that a timer already fired never stops a machine in use.
	generation uint64
}

var _ runner.Runtime = (*Machine)(nil)

// NewMachine returns a machine wrapper for the podman machine of that name, or an error naming the invalid input.
func NewMachine(name string, idleDelay time.Duration, commands Commands, inner runner.Runtime) (*Machine, error) {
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

// Run ensures the machine runs, then runs the container of the request. The container counts until it exits.
func (m *Machine) Run(ctx context.Context, request runner.Request) (<-chan struct{}, error) {
	if err := m.acquire(ctx); err != nil {
		return nil, err
	}
	exited, err := m.inner.Run(ctx, request)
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
func (m *Machine) List(ctx context.Context, class runner.ClassName) ([]string, error) {
	if err := m.ensureIdleBound(ctx); err != nil {
		return nil, err
	}
	return m.inner.List(ctx, class)
}

// ListDead ensures the machine runs, then lists the containers of the class that do not run.
// An inner runtime that cannot list them reports none.
func (m *Machine) ListDead(ctx context.Context, class runner.ClassName) ([]string, error) {
	lister, ok := m.inner.(runner.DeadLister)
	if !ok {
		return nil, nil
	}
	if err := m.ensureIdleBound(ctx); err != nil {
		return nil, err
	}
	return lister.ListDead(ctx, class)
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
	// Any other state can be a start in progress, whose helper runs before its virtual machine.
	if strings.TrimSpace(state) == stoppedState {
		m.stopLeftovers(ctx)
	}
	if _, err := m.commands.Output(ctx, "machine", "start", m.name); err != nil {
		return fmt.Errorf("start podman machine %s: %w", m.name, err)
	}
	m.logger().Info("podman machine started", m.attributes(logging.EventMachineStarted)...)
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
// A panic is written as scaler.panicked and exits the process.
func (m *Machine) expire(generation uint64) {
	defer logging.Recover(m.logger())
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation || m.containers != 0 {
		return
	}
	m.timer = nil
	// The machine is shared: a container of another service keeps it running.
	// Without a limit, a frozen machine would hold mu for ever.
	limited, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	foreign, err := m.commands.Output(limited, "ps", "--quiet")
	if err != nil {
		m.logger().Error("list podman containers failed, machine kept", m.attributes(logging.EventMachineListFailed, logging.Error(err))...)
		recorderOr(m.Metrics).PodmanError(err)
		return
	}
	if strings.TrimSpace(foreign) != "" {
		m.logger().Info("podman machine kept: a container runs", m.attributes(logging.EventMachineKept)...)
		return
	}
	// A shutdown never interrupts the stop: the machine would stay up for nothing.
	if _, err := m.commands.Output(context.Background(), "machine", "stop", m.name); err != nil {
		m.logger().Error("stop podman machine failed", m.attributes(logging.EventMachineStopFailed, logging.Error(err))...)
		recorderOr(m.Metrics).PodmanError(err)
		return
	}
	m.logger().Info("podman machine stopped", m.attributes(logging.EventMachineStopped)...)
}

// attributes returns the event and the machine name, followed by more.
func (m *Machine) attributes(event string, more ...any) []any {
	return append([]any{logging.Event(event), slog.String(logging.AttributeMachineName, m.name)}, more...)
}

func (m *Machine) logger() *slog.Logger {
	if m.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return m.Logger
}
