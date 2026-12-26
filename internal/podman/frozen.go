package podman

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"syscall"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

const (
	// probeTimeout is how long a healthy machine may take to list its containers.
	probeTimeout = 30 * time.Second
	// frozenProbes is how many probes in a row without an answer mean a frozen machine.
	frozenProbes = 4
)

// probe lists the containers of the running machine. After frozenProbes probes in a row without an answer, it kills the
// virtual machine, and the next check finds the machine stopped. An error is an answer. The caller holds mu.
func (m *Machine) probe(ctx context.Context) error {
	limited, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := m.commands.Output(limited, "ps", "--quiet")
	if err == nil || ctx.Err() != nil || !errors.Is(limited.Err(), context.DeadlineExceeded) {
		m.silentProbes = 0
		return nil
	}
	m.silentProbes++
	if m.silentProbes < frozenProbes {
		return nil
	}
	m.silentProbes = 0
	m.logger().Warn("podman machine frozen", m.attributes(logging.EventMachineFrozen, slog.Int(logging.AttributeBusyCount, m.containers))...)
	if err := m.kill(ctx); err != nil {
		return fmt.Errorf("kill podman machine %s: %w", m.name, err)
	}
	return nil
}

// kill ends the virtual machine at once: a frozen one does not answer a stop.
func (m *Machine) kill(ctx context.Context) error {
	if m.Processes == nil {
		return errors.New("the processes of the host are out of reach")
	}
	processes, err := m.Processes.List(ctx)
	if err != nil {
		return err
	}
	for _, proxy := range processes {
		socket, ok := proxySocket(proxy)
		if !ok || filepath.Base(socket) != m.name+"-gvproxy.sock" {
			continue
		}
		for _, p := range processes {
			if !usesSocket(p, socket) {
				continue
			}
			if err := m.Processes.Kill(p.PID); err != nil && !errors.Is(err, syscall.ESRCH) {
				return err
			}
			return nil
		}
	}
	return errors.New("its process is not found")
}
