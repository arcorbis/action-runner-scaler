package podman

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

const (
	nameArgument   = "--name"
	executableBits = os.FileMode(0o111)
	// stderrBytes bounds the part of a podman error output that an error carries.
	stderrBytes = 512
)

// Runtime runs the runner containers with the podman command.
// Every child process receives the base environment and nothing of the scaler's own.
type Runtime struct {
	// Logger receives one record per container exit. Nil discards them.
	Logger *slog.Logger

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

// Run starts `podman` with the arguments of the invocation, in the base environment plus the environment of the invocation.
// It returns once the process started. The process is not bound to ctx: a shutdown never kills a runner in its job.
// Its output is discarded. exited is closed after the process ended and its exit code was logged.
func (r *Runtime) Run(_ context.Context, invocation containerspec.Invocation) (<-chan struct{}, error) {
	name := runnerName(invocation.Arguments)
	command := exec.Command(r.path, invocation.Arguments...)
	command.Env = r.childEnvironment(invocation.Environment)
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start podman for runner %s: %w", name, err)
	}
	exited := make(chan struct{})
	go func() {
		// A non-zero exit is an ExitError; the code is logged, so the error adds nothing.
		_ = command.Wait()
		// ExitCode is -1 for a process killed by a signal.
		r.logger().Info("runner container exited", slog.String("name", name), slog.Int("exit_code", command.ProcessState.ExitCode()))
		close(exited)
	}()
	return exited, nil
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
	if _, err := r.output(ctx, "rm", "--force", "--ignore", "--", name); err != nil {
		return fmt.Errorf("stop container %s: %w", name, err)
	}
	return nil
}

// List returns the names of the containers of a size class, running or not.
func (r *Runtime) List(ctx context.Context, class sizeclass.Name) ([]string, error) {
	filter := "label=" + containerspec.ClassLabel + "=" + string(class)
	output, err := r.output(ctx, "ps", "--all", "--filter", filter, "--format", "{{.Names}}")
	if err != nil {
		return nil, fmt.Errorf("list containers of class %s: %w", class, err)
	}
	var names []string
	for _, line := range strings.Split(output, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// CPUSet returns the CPUs a container is pinned to, in ascending order.
// A container with no cpuset or an unreadable one is an error.
func (r *Runtime) CPUSet(ctx context.Context, name string) ([]int, error) {
	output, err := r.output(ctx, "inspect", "--format", "{{.HostConfig.CpusetCpus}}", "--", name)
	if err != nil {
		return nil, fmt.Errorf("read the cpuset of container %s: %w", name, err)
	}
	cpus, err := parseCPUSet(output)
	if err != nil {
		return nil, fmt.Errorf("read the cpuset of container %s: %w", name, err)
	}
	return cpus, nil
}

// HostCPUs returns the number of CPUs of the host that runs the containers: the podman machine, when there is one.
func (r *Runtime) HostCPUs(ctx context.Context) (int, error) {
	output, err := r.output(ctx, "info", "--format", "{{.Host.CPUs}}")
	if err != nil {
		return 0, fmt.Errorf("read the CPU count of the host: %w", err)
	}
	cpus, err := strconv.Atoi(strings.TrimSpace(output))
	if err != nil || cpus < 1 {
		return 0, fmt.Errorf("CPU count of the host %q is not a positive number", strings.TrimSpace(output))
	}
	return cpus, nil
}

// Output runs podman with the arguments in the base environment, waits for it and returns its standard output.
// A failure carries the start of the error output. It satisfies the Commands interface of the machine package.
func (r *Runtime) Output(ctx context.Context, arguments ...string) (string, error) {
	return r.output(ctx, arguments...)
}

// output runs podman in the base environment, waits for it and returns its standard output.
func (r *Runtime) output(ctx context.Context, arguments ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, r.path, arguments...)
	command.Env = r.childEnvironment(nil)
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if detail := strings.TrimSpace(truncate(stderr.String())); detail != "" {
			return "", fmt.Errorf("%w: %s", err, detail)
		}
		return "", err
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

// runnerName returns the value of --name in the arguments of `podman run`, or an empty string.
func runnerName(arguments []string) string {
	index := slices.Index(arguments, nameArgument)
	if index < 0 || index+1 >= len(arguments) {
		return ""
	}
	return arguments[index+1]
}

func truncate(text string) string {
	if len(text) > stderrBytes {
		return text[:stderrBytes]
	}
	return text
}
