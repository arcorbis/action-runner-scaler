package podman

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

const (
	executableBits = os.FileMode(0o111)
	// stderrBytes bounds the part of a podman error output that an error carries.
	stderrBytes = 512
)

// Runtime runs the runner containers with the podman command.
// Every child process receives the base environment and nothing of the scaler's own.
type Runtime struct {
	// Logger receives one record per container exit and per repair step. Nil discards them.
	Logger *slog.Logger
	// MachineName is the configured machine, empty when Podman runs directly on the host.
	MachineName string
	// Metrics counts each non-zero exit and each failed repair step. Nil counts nothing.
	Metrics Recorder

	path        string
	environment []string
}

// New returns a runtime for the podman binary at path, an absolute path to an executable file.
// The environment is the base of every child process, for example PATH, HOME, XDG_RUNTIME_DIR and CONTAINER_HOST.
func New(path string, environment []string) (*Runtime, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("podman path %q is not absolute", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("podman path %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("podman path %q is not a regular file", path)
	}
	if info.Mode().Perm()&executableBits == 0 {
		return nil, fmt.Errorf("podman path %q is not executable", path)
	}
	return &Runtime{path: path, environment: slices.Clone(environment)}, nil
}

// Run builds the invocation of the request and starts `podman` with its arguments, in the base environment plus the environment of the invocation.
// It returns once the process started. The process is not bound to ctx: a shutdown never kills a runner in its job.
// exited is closed after the process ended and its exit was logged.
func (r *Runtime) Run(_ context.Context, request runner.Request) (<-chan struct{}, error) {
	invocation, err := BuildInvocation(request)
	if err != nil {
		return nil, fmt.Errorf("build the container invocation: %w", err)
	}
	name := request.Name
	command := exec.Command(r.path, invocation.Arguments...)
	command.Env = r.childEnvironment(invocation.Environment)
	var output logging.ExitOutput
	stream := runner.ObserveOnline(&output, request.Online)
	command.Stdout, command.Stderr = stream, stream
	command.WaitDelay = 3 * time.Second
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start podman for runner %s: %w", name, err)
	}
	exited := make(chan struct{})
	sampleContext, stopSampling := context.WithCancel(context.Background())
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		r.sampleResources(sampleContext, request)
	}()
	go func() {
		// A non-zero exit is an ExitError; the code is logged, so the error adds nothing.
		_ = command.Wait()
		stopSampling()
		<-sampled
		// ExitCode is -1 for a process killed by a signal.
		code := command.ProcessState.ExitCode()
		level := slog.LevelInfo
		attributes := []any{logging.Event(logging.EventRunnerContainerExited),
			slog.String(logging.AttributeRunnerID, runner.ID(name)), slog.Int(logging.AttributeExitCode, code)}
		cause := output.Cause()
		if code != 0 {
			level = slog.LevelWarn
			if r.machineStopped() {
				cause = logging.ExitMachineStopped
			}
			attributes = append(attributes, logging.ExitCauseAttribute(cause))
			recorderOr(r.Metrics).NonZeroExit(request.Class.Name)
		}
		r.logger().Log(context.Background(), level, "runner container exited", attributes...)
		close(exited)
	}()
	return exited, nil
}

// machineStopped checks the VM separately from the container process, including exits without a status.
func (r *Runtime) machineStopped() bool {
	if r.MachineName == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	state, err := r.Output(ctx, "machine", "inspect", "--format", "{{.State}}", r.MachineName)
	return err == nil && strings.TrimSpace(state) == "stopped"
}

// Wait starts `podman wait` for the container of that name. The returned channel is closed when that process ends,
// which is when the container is gone, or when ctx ends.
func (r *Runtime) Wait(ctx context.Context, name string) (<-chan struct{}, error) {
	command := exec.CommandContext(ctx, r.path, "wait", "--", name)
	command.Env = r.childEnvironment(nil)
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start the wait for container %s: %w", name, err)
	}
	gone := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(gone)
	}()
	return gone, nil
}

// Stop removes the container of that name, running or not. A missing container is no error.
func (r *Runtime) Stop(ctx context.Context, name string) error {
	_, removeErr := r.output(ctx, "rm", "--force", "--ignore", "--", name)
	if removeErr == nil {
		return nil
	}

	// A stale container may appear in ps even though the store cannot resolve its name.
	id, err := r.containerID(ctx, name)
	if id != "" {
		_, err = r.output(ctx, "rm", "--force", "--ignore", "--", id)
		if err == nil {
			return nil
		}
		if r.MachineName != "" && notKnown(err) {
			if err = r.removeInMachine(ctx, name, id); err == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("stop container %s: %w", name, errors.Join(removeErr, err))
}

// containerID returns the full ID of the container of that name, or nothing when ps lists none.
func (r *Runtime) containerID(ctx context.Context, name string) (string, error) {
	filter := "name=^" + regexp.QuoteMeta(name) + "$"
	output, err := r.output(ctx, "ps", "--all", "--no-trunc", "--filter", filter, "--format", "{{.ID}}")
	id := strings.TrimSpace(output)
	if _, decodeErr := hex.DecodeString(id); err != nil || decodeErr != nil || len(id) != 64 {
		return "", err
	}
	return id, nil
}

// removeInMachine removes a container whose storage record is gone: the remote client refuses it, podman inside the
// machine does not. That podman also accepts an ID it does not hold, so ps must confirm the removal.
func (r *Runtime) removeInMachine(ctx context.Context, name, id string) error {
	if _, err := r.output(ctx, "machine", "ssh", r.MachineName, "podman", "rm", "--force", id); err != nil {
		return err
	}
	left, err := r.containerID(ctx, name)
	if err == nil && left != "" {
		err = errors.New("the container is still listed after its removal inside the machine")
	}
	return err
}

// notKnown tells whether podman failed because its storage does not hold the container.
func notKnown(err error) bool {
	var failed *logging.CommandError
	return errors.As(err, &failed) && failed.Cause == logging.ExitContainerNotKnown
}

// List returns the names of the containers of a size class, running or not.
func (r *Runtime) List(ctx context.Context, class runner.ClassName) ([]string, error) {
	filter := "label=" + ClassLabel + "=" + string(class)
	output, err := r.output(ctx, "ps", "--all", "--filter", filter, "--format", "{{.Names}}")
	if err != nil {
		return nil, fmt.Errorf("list containers of class %s: %w", class, err)
	}
	return names(output), nil
}

// names returns the non-empty lines of a podman output.
func names(output string) []string {
	var found []string
	for _, line := range strings.Split(output, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			found = append(found, name)
		}
	}
	return found
}

// ListDead returns the names of the containers of a size class that do not run: created, exited or stopped.
// Podman refuses the whole command for a state it does not know, such as the dead of Docker.
func (r *Runtime) ListDead(ctx context.Context, class runner.ClassName) ([]string, error) {
	output, err := r.output(ctx, "ps", "--all", "--filter", "label="+ClassLabel+"="+string(class),
		"--filter", "status=created", "--filter", "status=exited", "--filter", "status=stopped",
		"--format", "{{.Names}}")
	if err != nil {
		return nil, fmt.Errorf("list dead containers of class %s: %w", class, err)
	}
	return names(output), nil
}

// Output runs podman with the arguments in the base environment, waits for it and returns its standard output.
// A failure is a logging.CommandError that names the subcommand and carries the start of the error output.
// It satisfies the Commands interface of the machine package.
func (r *Runtime) Output(ctx context.Context, arguments ...string) (string, error) {
	return r.output(ctx, arguments...)
}

// output runs podman in the base environment, waits for it and returns its standard output.
func (r *Runtime) output(ctx context.Context, arguments ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, r.path, arguments...)
	// A child of podman can keep the output open after the end of the context.
	command.WaitDelay = 5 * time.Second
	if runtime.GOOS == "darwin" && len(arguments) >= 2 && arguments[0] == "machine" && arguments[1] == "start" {
		// The VM and its network helper must outlive the scaler's launchd process group.
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		// Podman handles SIGTERM by cleaning up the networking it started.
		command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	}
	command.Env = r.childEnvironment(nil)
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		var classifier logging.ExitOutput
		_, _ = classifier.Write(stderr.Bytes())
		return "", &logging.CommandError{
			Program: "podman", Verb: logging.CommandVerb(arguments, verbs), Cause: classifier.Cause(),
			Detail: strings.TrimSpace(truncate(stderr.String())), Err: err,
		}
	}
	return stdout.String(), nil
}

// childEnvironment returns a new, never nil, environment: a nil one would hand the scaler's own to the child.
func (r *Runtime) childEnvironment(more []string) []string {
	environment := make([]string, 0, len(r.environment)+len(more))
	environment = append(environment, r.environment...)
	return append(environment, more...)
}

func (r *Runtime) logger() *slog.Logger {
	if r.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return r.Logger
}

func truncate(text string) string {
	if len(text) > stderrBytes {
		return text[:stderrBytes]
	}
	return text
}
