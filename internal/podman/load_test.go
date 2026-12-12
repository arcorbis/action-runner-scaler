package podman_test

import (
	"context"
	"errors"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/runner/runnertest"
)

// loadCall is the call that reads the load of the test machine.
const loadCall = "machine ssh " + testMachine + " cat /proc/loadavg /proc/meminfo"

// loadOutput is /proc/loadavg then /proc/meminfo of a machine at load 11.65 with 6786 MiB available.
const loadOutput = "11.65 9.80 7.02 3/412 5121\nMemTotal:       16374272 kB\nMemFree:          812344 kB\nMemAvailable:    6949120 kB\n"

func TestTheLoadOfARunningMachineIsItsLoadAverageAndAvailableMemory(t *testing.T) {
	r := newMachineRig(t, podmantest.Running)
	r.commands.Outputs = map[string]string{loadCall: loadOutput}

	load, running, err := r.machine.Load(context.Background())
	if err != nil || !running {
		t.Fatalf("Load = %v, %v, want a running machine", running, err)
	}
	if want := (runner.Load{Average: 11.65, AvailableMiB: 6786}); load != want {
		t.Errorf("load = %+v, want %+v", load, want)
	}
}

func TestTheLoadOfAStoppedMachineIsNotReadAndTheMachineStaysStopped(t *testing.T) {
	r := newMachineRig(t, podmantest.Stopped)

	_, running, err := r.machine.Load(context.Background())
	if err != nil || running {
		t.Fatalf("Load = %v, %v, want a stopped machine and no error", running, err)
	}
	assertCalls(t, r.commands, "machine inspect --format {{.State}} "+testMachine)
}

func TestALoadThatCannotBeReadIsAnError(t *testing.T) {
	refused := errors.New("ssh refused")
	for name, commands := range map[string]*podmantest.Commands{
		"inspect":      {State: podmantest.Running, InspectErr: refused},
		"ssh":          {State: podmantest.Running, Errs: map[string]error{loadCall: refused}},
		"no load":      {State: podmantest.Running, Outputs: map[string]string{loadCall: ""}},
		"bad load":     {State: podmantest.Running, Outputs: map[string]string{loadCall: "high 1 1\nMemAvailable: 1024 kB\n"}},
		"no memory":    {State: podmantest.Running, Outputs: map[string]string{loadCall: "1.00 1 1\nMemTotal: 1024 kB\n"}},
		"bad memory":   {State: podmantest.Running, Outputs: map[string]string{loadCall: "1.00 1 1\nMemAvailable: lots kB\n"}},
		"empty memory": {State: podmantest.Running, Outputs: map[string]string{loadCall: "1.00 1 1\nMemAvailable:\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			machine, err := podman.NewMachine(testMachine, idleDelay, commands, &runnertest.Runtime{})
			if err != nil {
				t.Fatal(err)
			}
			if _, running, err := machine.Load(context.Background()); err == nil || running {
				t.Errorf("Load = %v, %v, want an error", running, err)
			}
		})
	}
}
