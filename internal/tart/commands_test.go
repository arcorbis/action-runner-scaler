package tart_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

// The test binary stands in for tart and ssh when childSwitch is in its environment.
const (
	childSwitch = "TART_TEST_CHILD"
	// childRecord is the file that receives the standard input, then the environment, one entry per line.
	childRecord = "TART_TEST_RECORD"
	childStdout = "TART_TEST_STDOUT"
	childStderr = "TART_TEST_STDERR"
	childExit   = "TART_TEST_EXIT"

	childLimit = 20 * time.Second
)

func TestMain(m *testing.M) {
	if os.Getenv(childSwitch) != "" {
		os.Exit(child())
	}
	os.Exit(m.Run())
}

func child() int {
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 90
	}
	if path := os.Getenv(childRecord); path != "" {
		record := string(input) + "\x00" + strings.Join(os.Environ(), "\n")
		if err := os.WriteFile(path, []byte(record), 0o600); err != nil {
			return 91
		}
	}
	fmt.Fprint(os.Stdout, os.Getenv(childStdout))
	fmt.Fprint(os.Stderr, os.Getenv(childStderr))
	code, _ := strconv.Atoi(os.Getenv(childExit))
	return code
}

// program returns the path of the test binary and an environment that makes it the fake with that behaviour.
func program(t *testing.T, behaviour ...string) (string, []string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return binary, append([]string{childSwitch + "=1"}, behaviour...)
}

func TestOutputReturnsTheStandardOutput(t *testing.T) {
	path, environment := program(t, childStdout+"=192.168.64.7\n")
	ctx, cancel := context.WithTimeout(context.Background(), childLimit)
	defer cancel()
	got, err := tart.System{Environment: environment}.Output(ctx, path, "ip")
	if err != nil || got != "192.168.64.7\n" {
		t.Fatalf("Output = %q, %v, want the address", got, err)
	}
}

func TestAFailedOutputCarriesTheStartOfItsErrorOutput(t *testing.T) {
	detail := "invented failure "
	detail += strings.Repeat("x", 513-len(detail))
	path, environment := program(t, childStderr+"="+detail, childExit+"=2")
	ctx, cancel := context.WithTimeout(context.Background(), childLimit)
	defer cancel()
	_, err := tart.System{Environment: environment}.Output(ctx, path, "clone")
	if err == nil || !strings.Contains(err.Error(), "invented failure") || !strings.Contains(err.Error(), "exit status 2") {
		t.Fatalf("Output error = %v, want the exit status and the error output", err)
	}
	if strings.Contains(err.Error(), detail[:513]) || !strings.Contains(err.Error(), detail[:512]) {
		t.Errorf("error %q does not hold exactly the first 512 bytes of the error output", err)
	}
}

func TestAFailedOutputWithoutErrorOutputIsItsExitStatus(t *testing.T) {
	path, environment := program(t, childExit+"=3")
	ctx, cancel := context.WithTimeout(context.Background(), childLimit)
	defer cancel()
	if _, err := (tart.System{Environment: environment}).Output(ctx, path, "stop"); err == nil || err.Error() != "exit status 3" {
		t.Fatalf("Output error = %v, want exit status 3", err)
	}
}

func TestStartWritesTheInputClosesItAndReportsTheExitCode(t *testing.T) {
	record := filepath.Join(t.TempDir(), "record")
	path, environment := program(t, childRecord+"="+record, childExit+"=4")
	exitCode, err := tart.System{Environment: environment}.Start(path, []string{"-o", "BatchMode=yes"}, "canary-jit\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-exitCode:
		if code != 4 {
			t.Errorf("exit code %d, want 4", code)
		}
	case <-time.After(childLimit):
		t.Fatal("the process did not end: its standard input stayed open")
	}
	if _, open := <-exitCode; open {
		t.Error("the exit code channel stays open after the exit code")
	}
	content, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	input, environ, _ := strings.Cut(string(content), "\x00")
	if input != "canary-jit\n" {
		t.Errorf("standard input = %q, want the JIT configuration and a newline", input)
	}
	if got := strings.Split(environ, "\n"); !slices.Equal(got, environment) {
		t.Errorf("environment = %q, want only %q", got, environment)
	}
}

func TestStartOfAMissingProgramFails(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	if _, err := (tart.System{}).Start(missing, nil, "", nil); err == nil {
		t.Fatal("Start of a missing program = nil error")
	}
}
