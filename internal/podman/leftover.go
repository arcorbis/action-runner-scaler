package podman

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

const (
	leftoverWait = 5 * time.Second
	leftoverPoll = 100 * time.Millisecond
)

// Process is a process of the user of the scaler.
type Process struct {
	PID     int
	Command string
}

// Processes lists and ends processes of the user of the scaler.
type Processes interface {
	List(ctx context.Context) ([]Process, error)
	Terminate(pid int) error
	Kill(pid int) error
}

// HostProcesses reaches the processes of this host.
type HostProcesses struct{}

// List returns the processes of the user with their whole command line.
func (HostProcesses) List(ctx context.Context) ([]Process, error) {
	output, err := exec.CommandContext(ctx, "/bin/ps", "-xwwo", "pid=,command=").Output()
	if err != nil {
		return nil, err
	}
	return parseProcesses(string(output)), nil
}

// Terminate asks the process to end.
func (HostProcesses) Terminate(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

// Kill ends the process without asking it.
func (HostProcesses) Kill(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}

func parseProcesses(output string) []Process {
	var processes []Process
	for line := range strings.Lines(output) {
		number, command, _ := strings.Cut(strings.TrimSpace(line), " ")
		if pid, err := strconv.Atoi(number); err == nil && pid > 1 {
			processes = append(processes, Process{PID: pid, Command: strings.TrimSpace(command)})
		}
	}
	return processes
}

// leftoverProxies returns the gvproxy processes of the machine whose socket no virtual machine uses.
func leftoverProxies(machine string, processes []Process) []Process {
	return slices.DeleteFunc(slices.Clone(processes), func(p Process) bool {
		socket, ok := proxySocket(p)
		return !ok || filepath.Base(socket) != machine+"-gvproxy.sock" ||
			slices.ContainsFunc(processes, func(other Process) bool { return usesSocket(other, socket) })
	})
}

// proxySocket returns the socket on which a gvproxy waits for its virtual machine.
func proxySocket(p Process) (string, bool) {
	arguments := strings.Fields(p.Command)
	if len(arguments) == 0 || filepath.Base(arguments[0]) != "gvproxy" {
		return "", false
	}
	i := slices.Index(arguments, "-listen-vfkit")
	if i < 0 || i+1 == len(arguments) {
		return "", false
	}
	return strings.CutPrefix(arguments[i+1], "unixgram://")
}

// usesSocket reports whether a virtual machine takes its network from the socket.
func usesSocket(p Process, socket string) bool {
	_, after, found := strings.Cut(p.Command, "unixSocketPath="+socket)
	return found && (after == "" || after[0] == ',' || after[0] == ' ')
}

// stopLeftovers ends the network helpers that an earlier start left behind, and waits for their end:
// a helper removes its socket and its PID file when it exits. The machine must be stopped. The caller holds mu.
// A failure is logged and does not keep the machine from starting.
func (m *Machine) stopLeftovers(ctx context.Context) {
	if m.Processes == nil {
		return
	}
	processes, err := m.Processes.List(ctx)
	if err != nil {
		m.logLeftoverFailure(err)
		return
	}
	for _, p := range leftoverProxies(m.name, processes) {
		if err := m.endLeftover(ctx, p); err != nil {
			m.logLeftoverFailure(err)
			continue
		}
		m.logger().Warn("podman machine leftover stopped",
			m.attributes(logging.EventMachineLeftoverStopped, slog.Int(logging.AttributeLeftoverPID, p.PID))...)
	}
}

func (m *Machine) endLeftover(ctx context.Context, p Process) error {
	if err := m.Processes.Terminate(p.PID); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, leftoverWait)
	defer cancel()
	for {
		processes, err := m.Processes.List(ctx)
		if err != nil {
			return err
		}
		if !slices.Contains(processes, p) {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("the network helper did not end")
		case <-time.After(leftoverPoll):
		}
	}
}

func (m *Machine) logLeftoverFailure(err error) {
	m.logger().Error("podman machine leftover not stopped", m.attributes(logging.EventMachineLeftoverFailed, logging.Error(err))...)
	recorderOr(m.Metrics).PodmanError(err)
}
