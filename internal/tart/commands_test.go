package tart_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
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
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case tart.SupervisorCommand:
			if syscall.Getpgrp() != os.Getpid() {
				os.Exit(89)
			}
			if fifo := os.Getenv(supervisorFIFO); fifo != "" {
				os.Exit(failToStart(fifo))
			}
			os.Exit(tart.Supervise(os.Stdin, tart.ReadyPipe(), slog.New(slog.NewJSONHandler(os.Stderr, nil))))
		case "fake-tart-starter":
			os.Exit(startFakeRunner())
		}
	}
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

func TestAFailedOutputNamesTheCommandAndTheCauseOfAllItsErrorOutput(t *testing.T) {
	stderr := strings.Repeat("x", 600) + " dial tcp canary-host 10.73.17.10:443: network is unreachable"
	path, environment := program(t, childStderr+"="+stderr, childExit+"=1")
	ctx, cancel := context.WithTimeout(context.Background(), childLimit)
	defer cancel()
	_, err := tart.System{Environment: environment}.Output(ctx, path, "clone", "ghcr.io/canary/macos:15", "canary-vm")
	var command *logging.CommandError
	if !errors.As(err, &command) {
		t.Fatalf("error %v is not a command error", err)
	}
	if want := "tart clone"; command.SafeMessage() != want {
		t.Errorf("SafeMessage = %q, want %q", command.SafeMessage(), want)
	}
	if command.Cause != logging.ExitNetwork {
		t.Errorf("cause = %q, want %q", command.Cause, logging.ExitNetwork)
	}
	if want := "tart clone: exit status 1: network"; message(t, err) != want {
		t.Errorf("exception.message = %q, want %q", message(t, err), want)
	}
}

func TestAProgramThatDoesNotStartNamesTheCommandNotThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "canary-dir", "tart")
	_, err := tart.System{}.Output(context.Background(), path, "delete", "canary-vm")
	var command *logging.CommandError
	if !errors.As(err, &command) {
		t.Fatalf("error %v is not a command error", err)
	}
	if want := "tart delete: fork/exec: no such file or directory"; message(t, err) != want {
		t.Errorf("exception.message = %q, want %q", message(t, err), want)
	}
}

// message returns the exception.message that a log line of the error holds.
func message(t *testing.T, err error) string {
	t.Helper()
	logs := loggingtest.New()
	logs.Logger().Error("tart failed", logging.Error(err))
	return logs.Records()[0].Attributes["exception.message"].String()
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

func startFakeRunner() int {
	home := os.Getenv("HOME")
	config := validConfig(tart.System{Environment: []string{"HOME=" + home}})
	config.TartPath = filepath.Join(home, "tart")
	config.SSHPath = filepath.Join(home, "ssh")
	runtime, err := tart.New(config)
	if err != nil {
		return 1
	}
	request := request()
	online := make(chan struct{})
	request.Online = func() { close(online) }
	if _, err := runtime.Run(context.Background(), request); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	select {
	case <-online:
		return 0
	case <-time.After(childLimit):
		return 3
	}
}

func TestTartSupervisorCompletesAfterStarterExits(t *testing.T) {
	home := t.TempDir()
	scripts := map[string]string{
		"tart": `#!/bin/sh
case "$1" in
clone) : > "$HOME/clone" ;;
ip) echo '192.0.2.1' ;;
list)
  if [ -e "$HOME/clone" ]; then
    echo '[{"Name":"invented-host-macos-0a1b2c3d","Source":"local"}]'
  else
    echo '[]'
  fi ;;
delete) /bin/rm "$HOME/clone"; : > "$HOME/done" ;;
esac
`,
		"ssh": `#!/bin/sh
IFS= read -r jit || exit 4
[ "$jit" = 'canary-jit-configuration' ] || exit 5
echo '2026-12-20 01:30:00Z: Listening for Jobs'
while [ ! -e "$HOME/release" ]; do /bin/sleep 0.02; done
echo 'connection refused canary-jit-configuration' >&2
exit 7
`,
	}
	for path, script := range scripts {
		if err := os.WriteFile(filepath.Join(home, path), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	release := filepath.Join(home, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	ctx, cancel := context.WithTimeout(t.Context(), childLimit)
	defer cancel()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(home, "structured.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	starter := exec.CommandContext(ctx, binary, "fake-tart-starter")
	starter.Env = []string{"HOME=" + home}
	starter.Stderr = logFile
	if err := starter.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "clone")); err != nil {
		t.Fatal("the VM must still exist after the starter exits")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(home, "done")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the departed starter's supervisor did not remove the clone")
		case <-time.After(20 * time.Millisecond):
		}
	}
	lines, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lines), "connection_refused") || strings.Contains(string(lines), jitConfig) {
		t.Fatal("expected classified diagnostics without the JIT configuration")
	}
}

func TestInputReachesTheProgram(t *testing.T) {
	got, err := tart.System{}.Input(context.Background(), "canary-input", "/bin/cat")
	if err != nil || got != "canary-input" {
		t.Errorf("Input = %q, %v", got, err)
	}
}

func TestAPipeCarriesTheOutputOfOneProgramToTheNext(t *testing.T) {
	target := filepath.Join(t.TempDir(), "out")
	err := tart.System{}.Pipe(context.Background(), []string{"/bin/echo", "canary"}, []string{"/bin/sh", "-c", "cat > " + target})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "canary\n" {
		t.Errorf("piped = %q, %v", got, err)
	}
}

func TestAPipeFailsWithEitherProgram(t *testing.T) {
	for name, programs := range map[string][2][]string{
		"the first":  {{"/bin/sh", "-c", "exit 3"}, {"/bin/cat"}},
		"the second": {{"/bin/echo", "canary"}, {"/bin/sh", "-c", "cat >/dev/null; exit 3"}},
		"no program": {{"/bin/echo", "canary"}, {"/opt/invented/missing"}},
	} {
		if err := (tart.System{}).Pipe(context.Background(), programs[0], programs[1]); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestAFailedScriptKeepsTheEndOfItsErrorOutput(t *testing.T) {
	_, err := tart.System{}.Input(context.Background(), "", "/bin/sh", "-c", "printf 'canary-start%0600d canary-end' 0 >&2; exit 1")
	if err == nil || !strings.Contains(err.Error(), "canary-end") || strings.Contains(err.Error(), "canary-start") {
		t.Errorf("error = %v", err)
	}
}
