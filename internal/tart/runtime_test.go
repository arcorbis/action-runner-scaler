package tart_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
	"github.com/arcorbis/action-runner-scaler/internal/tart/tarttest"
)

const (
	tartPath  = "/opt/invented/tart"
	sshPath   = "/opt/invented/ssh"
	keyPath   = "/opt/invented/keys/runner"
	image     = "invented-runner-image"
	guestUser = "runner"
	host      = "invented-host"
	address   = "192.168.64.7"
	name      = "invented-host-macos-0a1b2c3d"
	jitConfig = "canary-jit-configuration"

	boot      = 120 * time.Second
	longAfter = time.Hour
)

// rig is a runtime over fake commands and a recorder of its log.
type rig struct {
	runtime  *tart.Runtime
	commands *tarttest.Commands
	logs     *loggingtest.Recorder
}

func newRig(t *testing.T) rig {
	t.Helper()
	commands := &tarttest.Commands{Image: image, IP: address, Errs: map[string]error{}}
	runtime, err := tart.New(validConfig(commands))
	if err != nil {
		t.Fatal(err)
	}
	logs := loggingtest.New()
	runtime.Logger = logs.Logger()
	return rig{runtime: runtime, commands: commands, logs: logs}
}

func validConfig(commands tart.Commands) tart.Config {
	return tart.Config{
		TartPath: tartPath, SSHPath: sshPath, Image: image, GuestUser: guestUser, SSHKeyPath: keyPath,
		Host: host, BootTimeout: boot, Commands: commands,
	}
}

func request() runner.Request {
	return runner.Request{Name: name, Class: runner.MacOS(), Image: "ignored-image", JITConfig: jitConfig}
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

var (
	clone    = tartPath + " clone " + image + " " + name
	boots    = tartPath + " run --no-graphics " + name
	ip       = tartPath + " ip --wait 120 " + name
	ssh      = sshPath + " -i " + keyPath + " -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ServerAliveInterval=15 -o ServerAliveCountMax=4 " + guestUser + "@" + address + " IFS= read -r ACTIONS_RUNNER_INPUT_JITCONFIG; export ACTIONS_RUNNER_INPUT_JITCONFIG; exec ~/actions-runner/bin/Runner.Listener run"
	list     = tartPath + " list --format json"
	stop     = tartPath + " stop " + name
	deletion = tartPath + " delete " + name
)

func TestRunClonesBootsAndStartsTheRunnerThenDeletesTheVMAfterTheSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		exited, err := r.runtime.Run(context.Background(), request())
		if err != nil {
			t.Fatal(err)
		}
		if got, want := r.commands.Calls(), []string{clone, boots, ip, ssh}; !slices.Equal(got, want) {
			t.Fatalf("calls = %q\nwant %q", got, want)
		}
		if got, want := r.commands.Starts(), []tarttest.Start{{Call: boots}, {Call: ssh, Input: jitConfig + "\n"}}; !slices.Equal(got, want) {
			t.Fatalf("started = %q, want %q", got, want)
		}
		time.Sleep(longAfter)
		synctest.Wait()
		if isClosed(exited) || !slices.Contains(r.commands.VMs(), name) {
			t.Fatal("the runner ended or its VM went away while the SSH session runs")
		}

		r.commands.End(1, 0)
		synctest.Wait()
		if !isClosed(exited) {
			t.Fatal("exited is open after the SSH session ended")
		}
		if got, want := r.commands.Calls()[4:], []string{list, stop, deletion}; !slices.Equal(got, want) {
			t.Errorf("calls after the session = %q, want %q", got, want)
		}
		if vms := r.commands.VMs(); len(vms) != 0 {
			t.Errorf("VMs %q left after the runner ended", vms)
		}
	})
}

func TestTheJITConfigurationIsOnlyOnTheStandardInputOfSSH(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		if _, err := r.runtime.Run(context.Background(), request()); err != nil {
			t.Fatal(err)
		}
		r.commands.End(1, 0)
		synctest.Wait()
		for _, call := range r.commands.Calls() {
			if strings.Contains(call, jitConfig) {
				t.Errorf("call %q holds the JIT configuration", call)
			}
		}
		if n := len(r.logs.Records()); n != 1 {
			t.Fatalf("%d log records, want 1: %s", n, r.logs)
		}
		r.logs.CheckAll(t, jitConfig, host)
	})
}

func TestTheEndOfTheSessionIsLoggedWithItsExitCode(t *testing.T) {
	for _, c := range []struct {
		code   int
		level  slog.Level
		output string
		cause  string
	}{
		{0, slog.LevelInfo, "", ""},
		{1, slog.LevelWarn, "token not yet valid " + jitConfig, "clock_skew"},
		{-1, slog.LevelWarn, "", "unknown"},
	} {
		synctest.Test(t, func(t *testing.T) {
			r := newRig(t)
			r.commands.SSHOutput = c.output
			if _, err := r.runtime.Run(context.Background(), request()); err != nil {
				t.Fatal(err)
			}
			r.commands.End(1, c.code)
			synctest.Wait()
			records := r.logs.Events(logging.EventRunnerVMExited)
			if len(records) != 1 {
				t.Fatalf("%d runner.vm.exited records, want 1: %s", len(records), r.logs)
			}
			got := records[0]
			if got.Level != c.level || got.Attributes["process.exit.code"].Int64() != int64(c.code) || got.Attributes["runner.id"].String() != "0a1b2c3d" {
				t.Errorf("exit %d logged as %s %v, want %s with the code and the runner ID", c.code, got.Level, got.Attributes, c.level)
			}
			cause, present := got.Attributes["runner.exit.cause"]
			if present != (c.cause != "") || (present && cause.String() != c.cause) {
				t.Errorf("runner.exit.cause = %v, want %q", cause, c.cause)
			}
			r.logs.CheckAll(t, jitConfig, host)
		})
	}
}

func TestAFailedRemovalIsLoggedAndTheRunnerStillEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.Errs[deletion] = errors.New("invented deletion failure")
		exited, err := r.runtime.Run(context.Background(), request())
		if err != nil {
			t.Fatal(err)
		}
		r.commands.End(1, 0)
		synctest.Wait()
		if !isClosed(exited) {
			t.Fatal("exited is open after a failed removal")
		}
		failed := r.logs.Events(logging.EventRunnerVMRemoveFailed)
		if len(failed) != 1 || failed[0].Level != slog.LevelError || failed[0].Attributes["runner.id"].String() != "0a1b2c3d" {
			t.Fatalf("runner.vm.remove.failed records = %v, want one at ERROR with the runner ID", failed)
		}
		r.logs.CheckAll(t, "invented deletion failure", host)
	})
}

func TestAFailureBeforeSSHDeletesTheVMAndStartsNoSession(t *testing.T) {
	cases := []struct {
		name string
		edit func(*tarttest.Commands)
		want string
	}{
		{"boot", func(c *tarttest.Commands) { c.Errs[boots] = errors.New("invented boot failure") }, "start vm"},
		{"address", func(c *tarttest.Commands) { c.Errs[ip] = errors.New("invented timeout") }, "address"},
		{"malformed address", func(c *tarttest.Commands) { c.IP = "192.168.64.7; reboot" }, "address"},
		{"session", func(c *tarttest.Commands) { c.Errs[ssh] = errors.New("invented ssh failure") }, "start the runner"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			c.edit(r.commands)
			_, err := r.runtime.Run(context.Background(), request())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Run error = %v, want one about %q", err, c.want)
			}
			if vms := r.commands.VMs(); len(vms) != 0 {
				t.Errorf("VMs %q left after the failure", vms)
			}
			calls := r.commands.Calls()
			if !slices.Contains(calls, deletion) {
				t.Errorf("calls %q hold no deletion", calls)
			}
			if c.name != "session" && slices.Contains(calls, ssh) {
				t.Errorf("SSH started after the failure: %q", calls)
			}
		})
	}
}

func TestAnAddressThatNeverComesEndsTheBootAfterTheBootTimeoutAndAMargin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.Hang = map[string]bool{ip: true}
		start := time.Now()
		_, err := r.runtime.Run(context.Background(), request())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Run error = %v, want the deadline of the boot", err)
		}
		if waited := time.Since(start); waited <= boot || waited > boot+time.Minute {
			t.Errorf("the boot ended after %s, want a short margin beyond %s", waited, boot)
		}
		if vms := r.commands.VMs(); len(vms) != 0 {
			t.Errorf("VMs %q left after the timeout", vms)
		}
	})
}

func TestAFailedCloneStartsNothing(t *testing.T) {
	r := newRig(t)
	r.commands.Errs[clone] = errors.New("invented clone failure")
	if _, err := r.runtime.Run(context.Background(), request()); err == nil || !strings.Contains(err.Error(), "clone") {
		t.Fatalf("Run error = %v, want one about the clone", err)
	}
	if starts := r.commands.Starts(); len(starts) != 0 {
		t.Errorf("started %q after a failed clone", starts)
	}
}

func TestAFailedDeletionAfterAFailureIsReturnedWithIt(t *testing.T) {
	r := newRig(t)
	r.commands.Errs[ip] = errors.New("invented timeout")
	r.commands.Errs[deletion] = errors.New("invented deletion failure")
	_, err := r.runtime.Run(context.Background(), request())
	if err == nil || !strings.Contains(err.Error(), "invented timeout") || !strings.Contains(err.Error(), "invented deletion failure") {
		t.Fatalf("Run error = %v, want both failures", err)
	}
}

func TestStopOfAMissingVMIsNoError(t *testing.T) {
	r := newRig(t)
	if err := r.runtime.Stop(context.Background(), name); err != nil {
		t.Fatalf("Stop = %v, want nil", err)
	}
	if got := r.commands.Calls(); !slices.Equal(got, []string{list}) {
		t.Errorf("calls = %q, want only the list", got)
	}
}

func TestStopDeletesTheVMEvenWhenItsStopFails(t *testing.T) {
	r := newRig(t)
	r.commands.AddVM(name)
	r.commands.Errs[stop] = errors.New("invented: vm is not running")
	if err := r.runtime.Stop(context.Background(), name); err != nil {
		t.Fatalf("Stop = %v, want nil", err)
	}
	if got := r.commands.Calls(); !slices.Equal(got, []string{list, stop, deletion}) || len(r.commands.VMs()) != 0 {
		t.Errorf("calls = %q and VMs %q, want a stop and a deletion", got, r.commands.VMs())
	}
}

func TestStopReportsAFailedDeletionWithTheStopFailure(t *testing.T) {
	r := newRig(t)
	r.commands.AddVM(name)
	r.commands.Errs[stop] = errors.New("invented stop failure")
	r.commands.Errs[deletion] = errors.New("invented deletion failure")
	err := r.runtime.Stop(context.Background(), name)
	if err == nil || !strings.Contains(err.Error(), "invented stop failure") || !strings.Contains(err.Error(), "invented deletion failure") {
		t.Fatalf("Stop = %v, want both failures", err)
	}
}

func TestStopReportsAFailedList(t *testing.T) {
	r := newRig(t)
	r.commands.Errs[list] = errors.New("invented list failure")
	if err := r.runtime.Stop(context.Background(), name); err == nil {
		t.Fatal("Stop = nil after a failed list")
	}
}

func TestListReturnsTheVMsOfTheScalerForTheClass(t *testing.T) {
	r := newRig(t)
	for _, vm := range []string{name, "other-host-macos-0a1b2c3d", "invented-host-small-0a1b2c3d", "invented-host-macosx-0a1b2c3d", "invented-host-macos-ffffffff", "invented-host-macos-not-generated"} {
		r.commands.AddVM(vm)
	}
	got, err := r.runtime.List(context.Background(), "macos")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{name, "invented-host-macos-ffffffff"}; !slices.Equal(got, want) {
		t.Errorf("List = %q, want %q: the image, the registry image and other VMs are left out", got, want)
	}
}

func TestListAndRunRefuseAClassOutsideMacOS(t *testing.T) {
	r := newRig(t)
	if _, err := r.runtime.List(context.Background(), "small"); err == nil || !strings.Contains(err.Error(), "small") {
		t.Errorf("List(small) error = %v, want one naming the class", err)
	}
	small, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	linux := request()
	linux.Class = small
	if _, err := r.runtime.Run(context.Background(), linux); err == nil || !strings.Contains(err.Error(), "small") {
		t.Errorf("Run of a small runner error = %v, want one naming the class", err)
	}
	if calls := r.commands.Calls(); len(calls) != 0 {
		t.Errorf("calls %q for a refused class", calls)
	}
}

func TestListReportsAMalformedList(t *testing.T) {
	r := newRig(t)
	r.commands.Errs[list] = errors.New("invented list failure")
	if _, err := r.runtime.List(context.Background(), "macos"); err == nil {
		t.Fatal("List = nil error after a failed list")
	}
}

func TestWaitClosesOnceTheVMIsNoLongerListed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.AddVM(name)
		gone, err := r.runtime.Wait(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(longAfter)
		synctest.Wait()
		if isClosed(gone) {
			t.Fatal("Wait closed while the VM is listed")
		}
		r.commands.Errs[list] = errors.New("invented list failure")
		if err := r.runtime.Stop(context.Background(), name); err == nil {
			t.Fatal("Stop = nil during a failed list")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if isClosed(gone) {
			t.Fatal("Wait closed on a failed list")
		}
		delete(r.commands.Errs, list)
		if err := r.runtime.Stop(context.Background(), name); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if !isClosed(gone) {
			t.Fatal("Wait is open after the VM went away")
		}
	})
}

func TestWaitEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.AddVM(name)
		ctx, cancel := context.WithCancel(context.Background())
		gone, err := r.runtime.Wait(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		synctest.Wait()
		if !isClosed(gone) {
			t.Fatal("Wait is open after its context ended")
		}
	})
}

func TestWaitReportsAFirstFailedList(t *testing.T) {
	r := newRig(t)
	r.commands.Errs[list] = errors.New("invented list failure")
	if _, err := r.runtime.Wait(context.Background(), name); err == nil {
		t.Fatal("Wait = nil error after a failed list")
	}
}

func TestNewRefusesAMissingOrInvalidField(t *testing.T) {
	cases := []struct {
		name string
		edit func(*tart.Config)
		want string
	}{
		{"relative tart path", func(c *tart.Config) { c.TartPath = "tart" }, "tart path"},
		{"relative ssh path", func(c *tart.Config) { c.SSHPath = "ssh" }, "ssh path"},
		{"relative key path", func(c *tart.Config) { c.SSHKeyPath = "keys/runner" }, "ssh key path"},
		{"no image", func(c *tart.Config) { c.Image = "" }, "image"},
		{"no guest user", func(c *tart.Config) { c.GuestUser = "" }, "guest user"},
		{"no host", func(c *tart.Config) { c.Host = "" }, "host"},
		{"zero boot timeout", func(c *tart.Config) { c.BootTimeout = 0 }, "boot timeout"},
		{"boot timeout with a fraction", func(c *tart.Config) { c.BootTimeout = 1500 * time.Millisecond }, "boot timeout"},
		{"no commands", func(c *tart.Config) { c.Commands = nil }, "commands"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			config := validConfig(&tarttest.Commands{})
			c.edit(&config)
			if _, err := tart.New(config); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("New error = %v, want one naming %q", err, c.want)
			}
		})
	}
}

// panickingCommands panics on the list that follows the end of a session.
type panickingCommands struct {
	*tarttest.Commands
}

func (p panickingCommands) Output(ctx context.Context, path string, arguments ...string) (string, error) {
	if arguments[0] == "list" {
		var vms []string
		_ = vms[len(arguments)]
	}
	return p.Commands.Output(ctx, path, arguments...)
}

func TestAPanicAfterTheSessionIsLoggedAndEndsTheProcess(t *testing.T) {
	if loggingtest.IsChild(t) {
		commands := panickingCommands{&tarttest.Commands{Image: image, IP: address, Errs: map[string]error{}}}
		runtime, err := tart.New(validConfig(commands))
		if err != nil {
			t.Fatal(err)
		}
		runtime.Logger = loggingtest.StderrLogger(t)
		if _, err := runtime.Run(context.Background(), request()); err != nil {
			t.Fatal(err)
		}
		commands.End(1, 0)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	exit := loggingtest.RunChild(t)
	records := loggingtest.CheckLines(t, exit.Stderr, jitConfig)
	if exit.Code != 2 || len(records) != 2 || records[1].Event != logging.EventScalerPanicked {
		t.Fatalf("exit %d with %d lines, want 2 and a last scaler.panicked line: %s", exit.Code, len(records), exit.Stderr)
	}
	if trace := records[1].Attributes["exception.stacktrace"].String(); !strings.Contains(trace, "tart_test.panickingCommands.Output(") || !strings.Contains(trace, "(*Runtime).StartRunnerSession.func1()") {
		t.Errorf("the stack does not name the fake and the session goroutine:\n%s", trace)
	}
}

func TestRunSignalsOnlineFromSSHOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.SSHOutput = "2026-01-02 15:04:05Z: Listening for Jobs\r\n"
		req := request()
		online := make(chan struct{})
		req.Online = func() { close(online) }
		exited, err := r.runtime.Run(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		r.commands.End(1, 0)
		<-exited
		select {
		case <-online:
		default:
			t.Fatal("SSH output did not signal readiness")
		}
	})
}

func TestWaitRemovesAVMThatTheFirstListShowsStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.AddStoppedVM(name)
		gone, err := r.runtime.Wait(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !isClosed(gone) {
			t.Fatal("Wait is open on a stopped VM")
		}
		if vms := r.commands.VMs(); len(vms) != 0 {
			t.Errorf("VMs %q left after the wait", vms)
		}
		removed := r.logs.Events(logging.EventRunnerVMOrphanRemoved)
		if len(removed) != 1 || removed[0].Level != slog.LevelWarn || removed[0].Attributes["runner.id"].String() != "0a1b2c3d" {
			t.Fatalf("runner.vm.orphan.removed records = %v, want one at WARN with the runner ID", removed)
		}
		r.logs.CheckAll(t, host)
	})
}

func TestWaitRemovesAVMThatTwoListsInARowShowStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.AddVM(name)
		gone, err := r.runtime.Wait(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		r.commands.StopVM(name)
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if isClosed(gone) || len(r.commands.VMs()) != 1 {
			t.Fatal("Wait removed the VM after a single list that shows it stopped")
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if !isClosed(gone) {
			t.Fatal("Wait is open after two lists that show the VM stopped")
		}
		if vms := r.commands.VMs(); len(vms) != 0 {
			t.Errorf("VMs %q left after the wait", vms)
		}
		if n := len(r.logs.Events(logging.EventRunnerVMOrphanRemoved)); n != 1 {
			t.Errorf("%d runner.vm.orphan.removed records, want 1: %s", n, r.logs)
		}
	})
}

func TestWaitEndsOnAStoppedVMWhoseRemovalFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.commands.AddStoppedVM(name)
		r.commands.Errs[deletion] = errors.New("invented deletion failure")
		gone, err := r.runtime.Wait(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !isClosed(gone) {
			t.Fatal("Wait is open on a stopped VM whose removal failed")
		}
		failed := r.logs.Events(logging.EventRunnerVMRemoveFailed)
		if len(failed) != 1 || failed[0].Level != slog.LevelError || failed[0].Attributes["runner.id"].String() != "0a1b2c3d" {
			t.Fatalf("runner.vm.remove.failed records = %v, want one at ERROR with the runner ID", failed)
		}
		if n := len(r.logs.Events(logging.EventRunnerVMOrphanRemoved)); n != 0 {
			t.Errorf("%d runner.vm.orphan.removed records after a failed removal, want 0", n)
		}
		r.logs.CheckAll(t, "invented deletion failure", host)
	})
}

// listedAs answers every list with a fixed output and runs every other call on the fake.
type listedAs struct {
	*tarttest.Commands
	output string
}

func (l listedAs) Output(ctx context.Context, path string, arguments ...string) (string, error) {
	if arguments[0] == "list" {
		return l.output, nil
	}
	return l.Commands.Output(ctx, path, arguments...)
}

func TestWaitReadsTheStateOfTheVM(t *testing.T) {
	for _, c := range []struct {
		name    string
		fields  string
		removed bool
	}{
		{"state stopped", `"State":"stopped","Running":true`, true},
		{"state running", `"State":"running","Running":false`, false},
		{"state suspended", `"State":"suspended","Running":false`, false},
		{"no state, not running", `"Running":false`, true},
		{"no state, running", `"Running":true`, false},
		{"neither field", ``, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fields := c.fields
				if fields != "" {
					fields = "," + fields
				}
				commands := listedAs{&tarttest.Commands{Image: image, Errs: map[string]error{}},
					`[{"Name":"` + name + `","Source":"local"` + fields + `}]`}
				runtime, err := tart.New(validConfig(commands))
				if err != nil {
					t.Fatal(err)
				}
				gone, err := runtime.Wait(t.Context(), name)
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				synctest.Wait()
				if isClosed(gone) != c.removed || slices.Contains(commands.Calls(), deletion) != c.removed {
					t.Errorf("closed %t with calls %q, want a removal: %t", isClosed(gone), commands.Calls(), c.removed)
				}
			})
		})
	}
}
