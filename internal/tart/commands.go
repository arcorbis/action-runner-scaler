package tart

import (
	"bytes"
	"context"
	"io"
	"net/netip"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Commands runs the tart and ssh processes of the runtime.
type Commands interface {
	// Supervise starts a runner session in its booted VM and tracks it through cleanup.
	Supervise(runtime *Runtime, address netip.Addr, request runner.Request) (<-chan struct{}, error)
	// Output runs the program to its end and returns its standard output.
	Output(ctx context.Context, path string, arguments ...string) (string, error)
	// Start starts the program, writes input to its standard input and closes it. It returns once the process started.
	// The process is not bound to a context. The channel receives the exit code, -1 for a signal, then closes.
	Start(path string, arguments []string, input string, output io.Writer) (exitCode <-chan int, err error)
}

// System runs the programs on this host, each in the environment given and nothing of the scaler's own.
type System struct {
	Environment []string
}

// Output runs the program, tart. A failure is a logging.CommandError that names the subcommand and carries the start
// of its error output.
func (s System) Output(ctx context.Context, path string, arguments ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, path, arguments...)
	command.Env = s.Environment
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		var classifier logging.ExitOutput
		_, _ = classifier.Write(stderr.Bytes())
		return "", &logging.CommandError{
			Program: "tart", Verb: logging.CommandVerb(arguments, verbs), Cause: classifier.Cause(),
			Detail: strings.TrimSpace(truncate(stderr.String())), Err: err,
		}
	}
	return stdout.String(), nil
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
	command.WaitDelay = 3 * time.Second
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
var verbs = []string{"clone", "create", "delete", "get", "ip", "list", "pull", "push", "run", "set", "stop", "suspend"}

func truncate(text string) string {
	if len(text) > stderrBytes {
		return text[:stderrBytes]
	}
	return text
}
