package tart

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Commands runs the tart and ssh processes of the runtime.
type Commands interface {
	// Supervise starts a runner session in its booted VM and tracks it through cleanup.
	Supervise(runtime *Runtime, address netip.Addr, request runner.Request) (<-chan struct{}, error)
	// Output runs the program to its end and returns its standard output.
	Output(ctx context.Context, path string, arguments ...string) (string, error)
	// Input runs the program to its end with input on its standard input, and returns its standard output.
	Input(ctx context.Context, input, path string, arguments ...string) (string, error)
	// Pipe runs two programs, the output of from on the input of to.
	Pipe(ctx context.Context, from, to []string) error
	// Start starts the program, writes input to its standard input and closes it. It returns once the process started.
	// The process is not bound to a context. The channel receives the exit code, -1 for a signal, then closes.
	Start(path string, arguments []string, input string, output io.Writer) (exitCode <-chan int, err error)
}

// System runs the programs on this host, each in the environment given and nothing of the scaler's own.
type System struct {
	Environment []string
}

// Output runs the program. A failure is a logging.CommandError that names the program and its subcommand and carries
// the start of its error output.
func (s System) Output(ctx context.Context, path string, arguments ...string) (string, error) {
	return s.run(ctx, nil, path, arguments, truncate)
}

// Input is Output with input on the standard input of the program. A failure carries the end of its error output,
// where a script reports.
func (s System) Input(ctx context.Context, input, path string, arguments ...string) (string, error) {
	return s.run(ctx, strings.NewReader(input), path, arguments, tail)
}

func (s System) run(ctx context.Context, input io.Reader, path string, arguments []string, part func(string) string) (string, error) {
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, path, arguments...)
	command.Env = s.Environment
	command.Stdin = input
	command.Stdout = &stdout
	command.Stderr = &stderr
	command.WaitDelay = waitDelay
	if err := command.Run(); err != nil {
		return "", commandError(path, arguments, part(stderr.String()), stderr.Bytes(), err)
	}
	return stdout.String(), nil
}

// Pipe runs from and to, each a program followed by its arguments, with the standard output of from on the standard
// input of to. It returns the failures of both.
func (s System) Pipe(ctx context.Context, from, to []string) error {
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	var fromErrors, toErrors bytes.Buffer
	source := exec.CommandContext(ctx, from[0], from[1:]...)
	source.Env, source.Stdout, source.Stderr, source.WaitDelay = s.Environment, write, &fromErrors, waitDelay
	sink := exec.CommandContext(ctx, to[0], to[1:]...)
	sink.Env, sink.Stdin, sink.Stderr, sink.WaitDelay = s.Environment, read, &toErrors, waitDelay
	sourceErr := source.Start()
	sinkErr := sink.Start()
	// Each program holds its own end: the end of one is the end of the stream of the other.
	_ = write.Close()
	_ = read.Close()
	if sinkErr == nil {
		sinkErr = sink.Wait()
	}
	if sourceErr == nil {
		sourceErr = source.Wait()
	}
	if sinkErr != nil {
		sinkErr = commandError(to[0], to[1:], tail(toErrors.String()), toErrors.Bytes(), sinkErr)
	}
	if sourceErr != nil {
		sourceErr = commandError(from[0], from[1:], tail(fromErrors.String()), fromErrors.Bytes(), sourceErr)
	}
	return errors.Join(sinkErr, sourceErr)
}

// commandError names the program by its fixed name: a host tool of a build, or tart.
func commandError(path string, arguments []string, detail string, stderr []byte, err error) error {
	var classifier logging.ExitOutput
	_, _ = classifier.Write(stderr)
	program := filepath.Base(path)
	if !slices.Contains(hostTools, program) {
		program = "tart"
	}
	return &logging.CommandError{
		Program: program, Verb: logging.CommandVerb(arguments, verbs), Cause: classifier.Cause(),
		Detail: strings.TrimSpace(detail), Err: err,
	}
}

// Start starts the program with input on its standard input. Both output streams use output.
func (s System) Start(path string, arguments []string, input string, output io.Writer) (<-chan int, error) {
	command := exec.Command(path, arguments...)
	if runtime.GOOS == "darwin" && len(arguments) != 0 && arguments[0] == "run" {
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	command.Env = s.Environment
	command.Stdin = strings.NewReader(input)
	command.Stdout, command.Stderr = output, output
	command.WaitDelay = waitDelay
	if err := command.Start(); err != nil {
		return nil, err
	}
	exitCode := make(chan int, 1)
	go func() {
		// A non-zero exit is an ExitError; the exit code carries it.
		_ = command.Wait()
		exitCode <- command.ProcessState.ExitCode()
		close(exitCode)
	}()
	return exitCode, nil
}

// verbs are the subcommand words of tart that name a failed command in a log.
var verbs = []string{"clone", "create", "delete", "exec", "get", "ip", "list", "pull", "push", "rename", "run", "set", "stop", "suspend"}

// hostTools are the programs beside tart that name themselves in a log.
var hostTools = []string{"plutil", "ssh", "ssh-keygen", "tar"}

func truncate(text string) string {
	if len(text) > stderrBytes {
		return text[:stderrBytes]
	}
	return text
}

// tail returns the end of an error output, where a script reports its failure.
func tail(text string) string {
	if len(text) > stderrBytes {
		return text[len(text)-stderrBytes:]
	}
	return text
}
