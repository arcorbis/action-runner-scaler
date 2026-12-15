package loggingtest

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// childVariable holds the name of the test that a re-executed test binary runs as a child.
const childVariable = "LOGGINGTEST_CHILD"

// Exit is what a child process wrote on its standard error, and its exit code.
type Exit struct {
	Stderr string
	Code   int
}

// IsChild reports whether the test binary runs as the child of the current test.
func IsChild(t testing.TB) bool {
	return os.Getenv(childVariable) == t.Name()
}

// RunChild runs the current test again in a new process of the test binary, where IsChild is true,
// and returns its standard error and its exit code.
func RunChild(t testing.TB) Exit {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.count=1")
	command.Env = append(os.Environ(), childVariable+"="+t.Name())
	var stderr bytes.Buffer
	command.Stderr = &stderr
	err := command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return Exit{Stderr: stderr.String()}
	case errors.As(err, &exit):
		return Exit{Stderr: stderr.String(), Code: exit.ExitCode()}
	}
	t.Fatalf("run the child: %v", err)
	return Exit{}
}

// StderrLogger returns a logger that writes the data model to the standard error of the process, for a child.
func StderrLogger(t testing.TB) *slog.Logger {
	t.Helper()
	resource, err := logging.NewResource(logging.ResourceConfig{
		Version:   "test",
		LookupEnv: func(string) (string, bool) { return "", false },
		PID:       os.Getpid(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return slog.New(logging.NewHandler(os.Stderr, resource, nil))
}
