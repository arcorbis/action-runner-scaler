package podman_test

import (
	"context"
	"errors"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

const (
	proxy = "/opt/example/libexec/podman/gvproxy -mtu 1500 -listen-vfkit unixgram://"
	old   = "/var/example/T/podman/" + testMachine + "-gvproxy.sock"
	live  = "/tmp/podman/" + testMachine + "-gvproxy.sock"
)

// hostProcesses holds processes that end some time after their termination. Those of stubborn never end.
type hostProcesses struct {
	processes  []podman.Process
	stubborn   bool
	listErr    error
	killErr    error
	terminated []int
	killed     []int
	endsAt     time.Time
}

func (h *hostProcesses) List(context.Context) ([]podman.Process, error) {
	if !h.stubborn && len(h.terminated) > 0 && !time.Now().Before(h.endsAt) {
		h.processes = slices.DeleteFunc(h.processes, func(p podman.Process) bool { return slices.Contains(h.terminated, p.PID) })
	}
	return slices.Clone(h.processes), h.listErr
}

func (h *hostProcesses) Terminate(pid int) error {
	h.terminated = append(h.terminated, pid)
	h.endsAt = time.Now().Add(300 * time.Millisecond)
	return h.killErr
}

func (h *hostProcesses) Kill(pid int) error {
	h.killed = append(h.killed, pid)
	return h.killErr
}

func TestAStartStopsOnlyTheUnusedProxiesOfTheMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, podmantest.Stopped)
		host := &hostProcesses{processes: []podman.Process{
			{PID: 11, Command: proxy + old + " -pid-file /var/example/T/podman/gvproxy.pid"},
			{PID: 12, Command: proxy + live + " -forward-user core"},
			{PID: 13, Command: "/opt/example/bin/krunkit --device virtio-net,unixSocketPath=" + live + ",mac=5a:94:ef:00:00:01"},
			{PID: 14, Command: proxy + "/tmp/podman/other-" + testMachine + "-gvproxy.sock"},
			{PID: 15, Command: "/usr/bin/tail -f gvproxy -listen-vfkit unixgram://" + old},
			{PID: 16, Command: proxy},
		}}
		r.machine.Processes = host
		began := time.Now()
		if _, err := r.machine.List(t.Context(), "small"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(host.terminated, []int{11}) {
			t.Fatalf("terminated = %v, want only 11", host.terminated)
		}
		if waited := time.Since(began); waited < 300*time.Millisecond {
			t.Fatalf("the machine started after %v, before the end of the proxy", waited)
		}
		if r.commands.Count(startCall) != 1 {
			t.Fatalf("calls = %q, want one start", r.commands.Calls())
		}
		if got := len(r.logs.Events("machine.leftover.stopped")); got != 1 {
			t.Fatalf("machine.leftover.stopped = %d records, want 1", got)
		}
		time.Sleep(idleDelay)
		synctest.Wait()
	})
}

func TestProxiesAreKeptUnlessTheMachineIsStopped(t *testing.T) {
	for _, state := range []string{podmantest.Running, "starting", "unknown"} {
		t.Run(state, func(t *testing.T) {
			r := newMachineRig(t, state)
			host := &hostProcesses{processes: []podman.Process{{PID: 11, Command: proxy + old}}}
			r.machine.Processes = host
			if _, err := r.machine.Run(t.Context(), runner.Request{Name: "one"}); err != nil {
				t.Fatal(err)
			}
			if len(host.terminated) != 0 {
				t.Fatalf("terminated = %v, want none", host.terminated)
			}
		})
	}
}

func TestAProxyThatCannotBeStoppedDoesNotKeepTheMachineFromStarting(t *testing.T) {
	failure := errors.New("refused")
	for _, test := range []struct {
		name    string
		host    hostProcesses
		failed  int
		stopped int
	}{
		{"list fails", hostProcesses{listErr: failure}, 1, 0},
		{"termination refused", hostProcesses{killErr: syscall.EPERM}, 1, 0},
		{"never ends", hostProcesses{stubborn: true}, 1, 0},
		{"ended already", hostProcesses{killErr: syscall.ESRCH}, 0, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newMachineRig(t, podmantest.Stopped)
				test.host.processes = []podman.Process{{PID: 11, Command: proxy + old}}
				r.machine.Processes = &test.host
				if _, err := r.machine.List(t.Context(), "small"); err != nil {
					t.Fatal(err)
				}
				if r.commands.Count(startCall) != 1 {
					t.Fatalf("calls = %q, want one start", r.commands.Calls())
				}
				if failed, stopped := len(r.logs.Events("machine.leftover.stop.failed")), len(r.logs.Events("machine.leftover.stopped")); failed != test.failed || stopped != test.stopped {
					t.Fatalf("failed, stopped = %d, %d, want %d, %d", failed, stopped, test.failed, test.stopped)
				}
				time.Sleep(idleDelay)
				synctest.Wait()
			})
		})
	}
}

func TestRecoveryStopsTheProxiesBeforeTheStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, podmantest.Running)
		host := &hostProcesses{processes: []podman.Process{{PID: 11, Command: proxy + old}}}
		r.machine.Processes = host
		if _, err := r.machine.Run(t.Context(), runner.Request{Name: "one"}); err != nil {
			t.Fatal(err)
		}
		r.commands.SetState(podmantest.Stopped)
		if lost, err := r.machine.RecoverLost(t.Context()); !lost || err != nil {
			t.Fatalf("RecoverLost = %v, %v", lost, err)
		}
		if !slices.Equal(host.terminated, []int{11}) {
			t.Fatalf("terminated = %v, want 11", host.terminated)
		}
	})
}

func TestHostProcessesListsThisProcess(t *testing.T) {
	processes, err := podman.HostProcesses{}.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(processes, func(p podman.Process) bool { return p.PID == syscall.Getpid() && p.Command != "" }) {
		t.Fatalf("no process %d in the list of %d", syscall.Getpid(), len(processes))
	}
}

func TestRestartStopsTheProxiesBetweenTheStopAndTheStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMachineRig(t, podmantest.Running)
		host := &hostProcesses{processes: []podman.Process{{PID: 11, Command: proxy + old}}}
		r.machine.Processes = host
		if err := r.machine.Restart(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(host.terminated, []int{11}) || r.commands.Count(stopCall) != 1 || r.commands.Count(startCall) != 1 {
			t.Fatalf("terminated = %v, calls = %q, want 11 between a stop and a start", host.terminated, r.commands.Calls())
		}
		time.Sleep(idleDelay)
		synctest.Wait()
	})
}
