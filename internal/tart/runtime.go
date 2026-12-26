package tart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Config is what a runtime is built from.
type Config struct {
	// TartPath and SSHPath are absolute paths to the tart and ssh programs.
	TartPath string
	SSHPath  string
	// Image is the local tart VM that each runner VM is cloned from.
	Image string
	// GuestUser is the user that SSH logs in as, with the key at SSHKeyPath, an absolute path.
	GuestUser  string
	SSHKeyPath string
	// Host is the host label: the VMs of the scaler are named `<host>-<class>-<suffix>`.
	Host string
	// BootTimeout bounds the wait for the IP address of a booting VM. It is a whole number of seconds.
	BootTimeout time.Duration
	Commands    Commands
}

// Runtime runs one runner per disposable macOS VM. It implements runner.Runtime for the macos class.
type Runtime struct {
	// Logger receives one record per runner end, per removal of a stopped VM and per failed removal. Nil discards them.
	Logger *slog.Logger
	// Metrics counts each non-zero end of a session and each failed removal. Nil counts nothing.
	Metrics Recorder

	config Config
	// imageLock, held by one at a time, keeps a clone of the image and the swap of the image apart. It is a channel,
	// so that a wait ends with its context.
	imageLock chan struct{}
}

// vm is one VM or image of `tart list --format json`.
type vm struct {
	Name    string `json:"Name"`
	Source  string `json:"Source"`
	State   string `json:"State"`
	Running *bool  `json:"Running"`
}

// stopped reports a VM that tart lists as stopped. State decides when present, then Running. A VM listed with
// neither field is taken as running, so that a list from another version of tart never removes a running VM.
func (v vm) stopped() bool {
	if v.State != "" {
		return v.State == "stopped"
	}
	return v.Running != nil && !*v.Running
}

// New returns a runtime, or an error naming the first field of config that is missing or invalid.
func New(config Config) (*Runtime, error) {
	for _, path := range []struct{ name, value string }{
		{"tart path", config.TartPath}, {"ssh path", config.SSHPath}, {"ssh key path", config.SSHKeyPath},
	} {
		if !filepath.IsAbs(path.value) {
			return nil, fmt.Errorf("%s %q is not absolute", path.name, path.value)
		}
	}
	switch {
	case config.Image == "":
		return nil, errors.New("image is missing")
	case config.GuestUser == "":
		return nil, errors.New("guest user is missing")
	case config.Host == "":
		return nil, errors.New("host is missing")
	case config.BootTimeout < time.Second || config.BootTimeout%time.Second != 0:
		return nil, fmt.Errorf("boot timeout %s is not a whole number of seconds", config.BootTimeout)
	case config.Commands == nil:
		return nil, errors.New("commands are missing")
	}
	return &Runtime{config: config, imageLock: make(chan struct{}, 1)}, nil
}

// Run clones the image into a VM named after the request, boots it, waits for its IP address and starts the runner
// over SSH, with the JIT configuration on standard input. It returns once SSH started. exited is closed once the SSH
// session ended and the VM was stopped and deleted. A failure before SSH starts deletes the VM.
// The VM is not bound to ctx: a shutdown never stops a runner in its job.
func (r *Runtime) Run(ctx context.Context, request runner.Request) (<-chan struct{}, error) {
	if err := checkClass(request.Class.Name); err != nil {
		return nil, err
	}
	name := request.Name
	if !r.managedName(name) {
		return nil, errors.New("invalid managed VM name")
	}
	if err := r.cloneImage(ctx, name); err != nil {
		return nil, fmt.Errorf("clone the runner image into vm %s: %w", name, err)
	}
	exited, err := r.runClone(ctx, request)
	if err != nil {
		removeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeTimeout)
		defer cancel()
		if removeErr := r.Stop(removeCtx, name); removeErr != nil {
			return nil, errors.Join(err, removeErr)
		}
	}
	return exited, err
}

// cloneImage clones the image into the VM name, once no swap of the image runs.
func (r *Runtime) cloneImage(ctx context.Context, name string) error {
	unlock, err := r.lockImage(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = r.config.Commands.Output(ctx, r.config.TartPath, "clone", r.config.Image, name)
	return err
}

// lockImage takes the lock of the image, and returns the function that gives it back.
func (r *Runtime) lockImage(ctx context.Context) (unlock func(), err error) {
	select {
	case r.imageLock <- struct{}{}:
		return func() { <-r.imageLock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *Runtime) runClone(ctx context.Context, request runner.Request) (<-chan struct{}, error) {
	address, err := r.boot(ctx, request.Name)
	if err != nil {
		return nil, err
	}
	return r.config.Commands.Supervise(r, address, request)
}

// StartRunnerSession starts SSH and owns its completion and VM cleanup.
// The returned channel reports a status after the session and cleanup finish.
func (r *Runtime) StartRunnerSession(address netip.Addr, request runner.Request) (<-chan int, error) {
	if !r.managedName(request.Name) {
		return nil, errors.New("invalid managed VM name")
	}
	var output logging.ExitOutput
	session, err := r.startSSH(request.Name, request.JITConfig, address, runner.ObserveOnline(&output, request.Online))
	if err != nil {
		return nil, err
	}
	exited := make(chan int, 1)
	go func() {
		defer logging.Recover(r.logger())
		defer close(exited)
		code := <-session
		var status int
		if code != 0 {
			status |= supervisorRunnerFailed
			r.metrics().NonZeroExit(request.Class.Name)
		}
		if err := r.finishSession(request.Name, code, output.Cause()); err != nil {
			status |= supervisorRemovalFailed
			r.metrics().TartError(err)
		}
		exited <- status
	}()
	return exited, nil
}

func (r *Runtime) finishSession(name string, code int, cause logging.ExitCause) error {
	level := slog.LevelInfo
	attributes := []any{logging.Event(logging.EventRunnerVMExited),
		slog.String(logging.AttributeRunnerID, runner.ID(name)), slog.Int(logging.AttributeExitCode, code)}
	if code != 0 {
		level = slog.LevelWarn
		attributes = append(attributes, logging.ExitCauseAttribute(cause))
	}
	r.logger().Log(context.Background(), level, "runner vm exited", attributes...)
	removeCtx, cancel := context.WithTimeout(context.Background(), removeTimeout)
	defer cancel()
	err := r.Stop(removeCtx, name)
	if err != nil {
		r.logger().Error("runner vm not removed", logging.Event(logging.EventRunnerVMRemoveFailed),
			slog.String(logging.AttributeRunnerID, runner.ID(name)), logging.Error(err))
	}
	return err
}

// boot starts the cloned VM and discovers its address.
func (r *Runtime) boot(ctx context.Context, name string) (netip.Addr, error) {
	if _, err := r.config.Commands.Start(r.config.TartPath, []string{"run", "--no-graphics", name}, "", nil); err != nil {
		return netip.Addr{}, fmt.Errorf("start vm %s: %w", name, err)
	}
	ipCtx, cancel := context.WithTimeout(ctx, r.config.BootTimeout+ipMargin)
	defer cancel()
	seconds := strconv.Itoa(int(r.config.BootTimeout / time.Second))
	output, err := r.config.Commands.Output(ipCtx, r.config.TartPath, "ip", "--wait", seconds, name)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("wait for the address of vm %s: %w", name, err)
	}
	address, err := netip.ParseAddr(strings.TrimSpace(output))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("address of vm %s: %w", name, err)
	}
	return address, nil
}

func (r *Runtime) startSSH(name, jitConfig string, address netip.Addr, outputTail io.Writer) (<-chan int, error) {
	session, err := r.config.Commands.Start(r.config.SSHPath, r.sshArguments(address, remoteCommand), jitConfig+"\n", outputTail)
	if err != nil {
		return nil, fmt.Errorf("start the runner in vm %s: %w", name, err)
	}
	return session, nil
}

// sshArguments returns the arguments of ssh that run remote in the VM at address.
func (r *Runtime) sshArguments(address netip.Addr, remote ...string) []string {
	return append([]string{
		"-i", r.config.SSHKeyPath,
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "ServerAliveInterval=" + strconv.Itoa(int(aliveInterval/time.Second)),
		"-o", "ServerAliveCountMax=" + strconv.Itoa(aliveCountMax),
		r.config.GuestUser + "@" + address.String(),
	}, remote...)
}

// Stop stops and deletes the VM of that name. A missing VM is no error. A VM that the deletion removed is no
// error either, whatever the stop reported: a VM that never booted has nothing to stop.
func (r *Runtime) Stop(ctx context.Context, name string) error {
	if !r.managedName(name) {
		return errors.New("invalid managed VM name")
	}
	return r.remove(ctx, name)
}

// remove stops and deletes the local VM of that name, as Stop does, whatever the name is.
func (r *Runtime) remove(ctx context.Context, name string) error {
	vms, err := r.list(ctx)
	if err != nil {
		return fmt.Errorf("stop vm %s: %w", name, err)
	}
	if !slices.ContainsFunc(vms, func(v vm) bool { return v.Source == "local" && v.Name == name }) {
		return nil
	}
	_, stopErr := r.config.Commands.Output(ctx, r.config.TartPath, "stop", name)
	if _, err := r.config.Commands.Output(ctx, r.config.TartPath, "delete", name); err != nil {
		remaining, listErr := r.list(ctx)
		if listErr == nil && !slices.ContainsFunc(remaining, func(v vm) bool { return v.Source == "local" && v.Name == name }) {
			return nil
		}
		return fmt.Errorf("delete vm %s: %w", name, errors.Join(err, stopErr))
	}
	return nil
}

// Wait returns a channel that is closed once no VM of that name is listed, or once ctx ends.
// A failed list is retried at the next poll. A VM that the first list shows stopped, or that two successful lists in
// a row show stopped, holds no runner: Wait deletes it and closes the channel, even when the deletion fails.
func (r *Runtime) Wait(ctx context.Context, name string) (<-chan struct{}, error) {
	vms, err := r.list(ctx)
	if err != nil {
		return nil, fmt.Errorf("wait for vm %s: %w", name, err)
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		stoppedBefore := true
		for {
			if err == nil {
				index := slices.IndexFunc(vms, func(v vm) bool { return v.Source == "local" && v.Name == name })
				if index < 0 {
					return
				}
				stopped := vms[index].stopped()
				if stopped && stoppedBefore {
					r.removeStopped(ctx, name)
					return
				}
				stoppedBefore = stopped
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return
			}
			vms, err = r.list(ctx)
		}
	}()
	return gone, nil
}

// removeStopped deletes a stopped VM that no supervisor holds, and logs the removal or its failure.
func (r *Runtime) removeStopped(ctx context.Context, name string) {
	removeCtx, cancel := context.WithTimeout(ctx, removeTimeout)
	defer cancel()
	if err := r.Stop(removeCtx, name); err != nil {
		r.logger().Error("runner vm not removed", logging.Event(logging.EventRunnerVMRemoveFailed),
			slog.String(logging.AttributeRunnerID, runner.ID(name)), logging.Error(err))
		r.metrics().TartError(err)
		return
	}
	r.logger().Warn("stopped runner vm removed", logging.Event(logging.EventRunnerVMOrphanRemoved),
		slog.String(logging.AttributeRunnerID, runner.ID(name)))
}

// List returns the names of the VMs of the class that the scaler named. The class must be macos.
func (r *Runtime) List(ctx context.Context, class runner.ClassName) ([]string, error) {
	if err := checkClass(class); err != nil {
		return nil, err
	}
	vms, err := r.list(ctx)
	if err != nil {
		return nil, fmt.Errorf("list vms of class %s: %w", class, err)
	}
	var names []string
	for _, v := range vms {
		if v.Source == "local" && r.managedName(v.Name) {
			names = append(names, v.Name)
		}
	}
	return names, nil
}

func (r *Runtime) managedName(name string) bool {
	return name != r.config.Image && runner.IsName(r.config.Host, runner.MacOS().Name, name)
}

func (r *Runtime) list(ctx context.Context) ([]vm, error) {
	output, err := r.config.Commands.Output(ctx, r.config.TartPath, "list", "--format", "json")
	if err != nil {
		return nil, err
	}
	var vms []vm
	if err := json.Unmarshal([]byte(output), &vms); err != nil {
		return nil, fmt.Errorf("read the list of vms: %w", err)
	}
	return vms, nil
}

// checkClass refuses a class that does not run on the macos backend.
func checkClass(class runner.ClassName) error {
	if class != runner.MacOS().Name {
		return fmt.Errorf("class %q does not run in a macOS VM", class)
	}
	return nil
}

func (r *Runtime) logger() *slog.Logger {
	if r.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return r.Logger
}
