package podman_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

const (
	sentinel   = "sentinel-jit-0f3a9c71"
	testRunner = "mac-mini-small-abcdef012345"
	waitLimit  = 30 * time.Second
)

var _ runner.Runtime = (*podman.Runtime)(nil)

func TestMain(m *testing.M) {
	podmantest.Main(m)
}

type rig struct {
	runtime *podman.Runtime
	base    []string
	record  string
	gate    string
	done    string
	logs    *loggingtest.Recorder
}

// newRig returns a runtime whose podman is the fake. Each pair of extra holds a variable of the fake's environment.
func newRig(t *testing.T, extra ...string) *rig {
	t.Helper()
	directory := t.TempDir()
	r := &rig{
		record: filepath.Join(directory, "record"),
		gate:   filepath.Join(directory, "gate"),
		done:   filepath.Join(directory, "done"),
		logs:   loggingtest.New(),
	}
	r.base = []string{
		"PATH=/usr/bin",
		"HOME=/home/runner-host",
		"XDG_RUNTIME_DIR=/run/user/1000",
		podmantest.Switch + "=1",
		podmantest.Record + "=" + r.record,
	}
	r.base = append(r.base, extra...)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r.runtime, err = podman.New(binary, r.base)
	if err != nil {
		t.Fatal(err)
	}
	r.runtime.Logger = r.logs.Logger()
	return r
}

// gated returns the extra variables that hold the fake at its gate, until release.
func (r *rig) gated() []string {
	return []string{podmantest.Gate + "=" + r.gate, podmantest.Done + "=" + r.done}
}

func (r *rig) release(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(r.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func runRequest(t *testing.T) runner.Request {
	t.Helper()
	class, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	return runner.Request{Name: testRunner, Class: class, Image: "registry.invalid/runner:1", JITConfig: sentinel}
}

// invocation returns the invocation that Run must start for the request of the tests.
func invocation(t *testing.T) podman.Invocation {
	t.Helper()
	built, err := podman.BuildInvocation(runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	return built
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func awaitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(waitLimit):
		t.Fatal("channel not closed in time")
	}
}

func sorted(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}

func TestRunPassesTheArgumentsVerbatim(t *testing.T) {
	r := newRig(t)
	want := invocation(t)
	exited, err := r.runtime.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	calls := podmantest.ReadCalls(t, r.record)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if !slices.Equal(calls[0].Arguments, want.Arguments) {
		t.Fatalf("arguments = %q, want %q", calls[0].Arguments, want.Arguments)
	}
	for _, argument := range calls[0].Arguments {
		if strings.Contains(argument, sentinel) {
			t.Fatalf("argument %q holds the JIT value", argument)
		}
	}
}

func TestRunEnvironmentIsTheBasePlusTheInvocation(t *testing.T) {
	t.Setenv("ACTION_RUNNER_SCALER_TEST_LEAK", "leak-0f3a9c71")
	r := newRig(t)
	want := invocation(t)
	exited, err := r.runtime.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	got := podmantest.ReadCalls(t, r.record)[0].Environment
	for _, entry := range got {
		if strings.Contains(entry, "leak-0f3a9c71") {
			t.Fatalf("environment holds %q of the scaler process", entry)
		}
	}
	expected := append(slices.Clone(r.base), want.Environment...)
	if !slices.Equal(sorted(got), sorted(expected)) {
		t.Fatalf("environment = %q, want %q", sorted(got), sorted(expected))
	}
}

func TestRunEnvironmentWithoutBaseIsTheInvocationOnly(t *testing.T) {
	t.Setenv("ACTION_RUNNER_SCALER_TEST_LEAK", "leak-0f3a9c71")
	r := newRig(t)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bare, err := podman.New(binary, []string{podmantest.Switch + "=1", podmantest.Record + "=" + r.record})
	if err != nil {
		t.Fatal(err)
	}
	exited, err := bare.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	want := []string{podmantest.Switch + "=1", podmantest.Record + "=" + r.record, "ACTIONS_RUNNER_INPUT_JITCONFIG=" + sentinel}
	if got := podmantest.ReadCalls(t, r.record)[0].Environment; !slices.Equal(sorted(got), sorted(want)) {
		t.Fatalf("environment = %q, want %q", sorted(got), sorted(want))
	}
}

func TestRunDoesNotChangeTheBaseEnvironment(t *testing.T) {
	r := newRig(t)
	before := slices.Clone(r.base)
	for range 2 {
		exited, err := r.runtime.Run(context.Background(), runRequest(t))
		if err != nil {
			t.Fatal(err)
		}
		awaitClosed(t, exited)
	}
	for _, c := range podmantest.ReadCalls(t, r.record) {
		if n := countPrefix(c.Environment, "ACTIONS_RUNNER_INPUT_JITCONFIG="); n != 1 {
			t.Fatalf("the JIT variable appears %d times, want 1", n)
		}
	}
	if !slices.Equal(r.base, before) {
		t.Fatalf("the base environment changed to %q", r.base)
	}
}

func countPrefix(values []string, prefix string) int {
	n := 0
	for _, value := range values {
		if strings.HasPrefix(value, prefix) {
			n++
		}
	}
	return n
}

func TestRunExitedStaysOpenWhileTheContainerRuns(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, r.gated()...)
	exited, err := r.runtime.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if isClosed(exited) {
		t.Fatal("exited is closed before the container ended")
	}
	r.release(t)
	awaitClosed(t, exited)
	if _, err := os.Stat(r.done); err != nil {
		t.Fatalf("the container did not run to its end: %v", err)
	}
}

func TestRunIsNotBoundToItsContext(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, r.gated()...)
	ctx, cancel := context.WithCancel(context.Background())
	exited, err := r.runtime.Run(ctx, runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	r.release(t)
	awaitClosed(t, exited)
	if _, err := os.Stat(r.done); err != nil {
		t.Fatalf("the container did not outlive its context: %v", err)
	}
	exitedRecord := r.containerExit(t)
	if exitedRecord.Level != slog.LevelInfo || exitedRecord.Attributes["process.exit.code"].Any() != int64(0) {
		t.Fatalf("exit record = %v, want INFO with code 0", exitedRecord)
	}
}

func TestRunLogsANonZeroExitCodeAtWarnWithTheRunnerID(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, podmantest.Exit+"=127", podmantest.Stderr+"=connection refused "+sentinel)
	exited, err := r.runtime.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	r.logs.CheckAll(t, testRunner, sentinel)
	record := r.containerExit(t)
	if record.Level != slog.LevelWarn {
		t.Errorf("level = %s, want WARN for a non-zero code", record.Level)
	}
	if got := record.Attributes["process.exit.code"].Any(); got != int64(127) {
		t.Errorf("process.exit.code = %v, want 127", got)
	}
	if got := record.Attributes["runner.exit.cause"].String(); got != "connection_refused" {
		t.Errorf("runner.exit.cause = %q, want connection_refused", got)
	}
	if got := record.Attributes["runner.id"].String(); got != "abcdef012345" {
		t.Errorf("runner.id = %q, want the suffix of the name", got)
	}
}

// containerExit returns the one container exit record.
func (r *rig) containerExit(t *testing.T) loggingtest.Record {
	t.Helper()
	records := r.logs.Events("runner.container.exited")
	if len(records) != 1 {
		t.Fatalf("%d container exit records, want 1:\n%s", len(records), r.logs)
	}
	return records[0]
}

func TestRunDiscardsTheOutput(t *testing.T) {
	stdoutReader, stdoutWriter := pipe(t)
	stderrReader, stderrWriter := pipe(t)
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutWriter, stderrWriter
	restore := func() { os.Stdout, os.Stderr = stdout, stderr }
	defer restore()
	r := newRig(t)
	r.runtime = withEnvironment(t, r, podmantest.Stdout+"=output-0f3a9c71", podmantest.Stderr+"=error-0f3a9c71")
	exited, err := r.runtime.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	restore()
	for _, ends := range [][2]*os.File{{stdoutReader, stdoutWriter}, {stderrReader, stderrWriter}} {
		if err := ends[1].Close(); err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(ends[0])
		if err != nil {
			t.Fatal(err)
		}
		if len(content) != 0 {
			t.Fatalf("the container output reached the scaler: %q", content)
		}
	}
	if logs := r.logs.String(); strings.Contains(logs, "0f3a9c71") {
		t.Fatalf("logs hold the output of the container: %q", logs)
	}
}

func pipe(t *testing.T) (reader, writer *os.File) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	return reader, writer
}

func TestRunStartFailureNamesTheRunnerNotTheJITValue(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "podman")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runtime, err := podman.New(path, []string{"PATH=/usr/bin"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	exited, err := runtime.Run(context.Background(), runRequest(t))
	if err == nil {
		t.Fatal("Run succeeded without a podman binary")
	}
	if exited != nil {
		t.Fatal("Run returned a channel with its error")
	}
	if !strings.Contains(err.Error(), testRunner) {
		t.Fatalf("error %q does not name the runner", err)
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Fatalf("error %q holds the JIT value", err)
	}
}

func TestNewRejectsAPathThatIsNotAnExecutable(t *testing.T) {
	directory := t.TempDir()
	plain := filepath.Join(directory, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		path string
	}{
		{"empty", ""},
		{"relative", "podman"},
		{"relative with a directory", "bin/podman"},
		{"missing", filepath.Join(directory, "absent")},
		{"directory", directory},
		{"not executable", plain},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime, err := podman.New(test.path, nil)
			if err == nil {
				t.Fatalf("New(%q) succeeded", test.path)
			}
			if runtime != nil {
				t.Fatal("New returned a runtime with its error")
			}
			if !strings.Contains(err.Error(), test.path) {
				t.Fatalf("error %q does not name the path %q", err, test.path)
			}
		})
	}
}

func TestNewRejectsARelativePathToAnExecutable(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(directory, binary)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := podman.New(relative, nil); err == nil || !strings.Contains(err.Error(), relative) {
		t.Fatalf("New(%q) error = %v, want one naming the path", relative, err)
	}
}

func TestNewKeepsItsOwnCopyOfTheEnvironment(t *testing.T) {
	r := newRig(t)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	environment := slices.Clone(r.base)
	runtime, err := podman.New(binary, environment)
	if err != nil {
		t.Fatal(err)
	}
	environment[0] = "PATH=/changed"
	exited, err := runtime.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	if got := podmantest.ReadCalls(t, r.record)[0].Environment; !slices.Contains(got, r.base[0]) {
		t.Fatalf("environment = %q, want %q kept", got, r.base[0])
	}
}

func TestEmptyEnvironmentIsNotTheScalers(t *testing.T) {
	t.Setenv("ACTION_RUNNER_SCALER_PARENT_ONLY", "1")
	path := filepath.Join(t.TempDir(), "podman")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n/usr/bin/env\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runtime, err := podman.New(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := runtime.Output(context.Background(), "ps")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "ACTION_RUNNER_SCALER_PARENT_ONLY") {
		t.Fatalf("the child inherited the scaler's environment: %q", got)
	}
}

func TestNewAcceptsAnExecutable(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := podman.New(binary, nil); err != nil {
		t.Fatal(err)
	}
}

func TestStopRemovesTheContainerWithExactArguments(t *testing.T) {
	r := newRig(t)
	if err := r.runtime.Stop(context.Background(), testRunner); err != nil {
		t.Fatal(err)
	}
	want := []string{"rm", "--force", "--ignore", "--", testRunner}
	assertSingleCall(t, r, want)
}

func TestStopFailureNamesTheContainer(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, podmantest.Exit+"=125", podmantest.Stderr+"=boom")
	err := r.runtime.Stop(context.Background(), testRunner)
	if err == nil {
		t.Fatal("Stop succeeded after a non-zero exit")
	}
	if !strings.Contains(err.Error(), testRunner) {
		t.Fatalf("error %q does not name the container", err)
	}
}

func TestStopRetriesAStaleContainerByFullID(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	binary := filepath.Join(t.TempDir(), "podman")
	script := `#!/bin/sh
case "$*" in
  'rm --force --ignore -- ` + testRunner + `') exit 125 ;;
  'ps --all --no-trunc --filter name=^` + testRunner + `$ --format {{.ID}}') printf '%s\n' '` + id + `' ;;
  'rm --force --ignore -- ` + id + `') exit 0 ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	runtime, err := podman.New(binary, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Stop(t.Context(), testRunner); err != nil {
		t.Fatalf("Stop did not retry with the full container ID: %v", err)
	}
}

func TestStopRemovesAContainerWithoutStorageInsideTheMachine(t *testing.T) {
	const (
		id       = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		notKnown = `Error: getting container from store "0123456789ab": container not known`
		inside   = "machine ssh action-runners podman rm --force " + id
	)
	cases := map[string]struct {
		machine, failure string
		insideExit       int
		stays            bool
		wantInside, want bool
	}{
		"the machine removes it":          {"action-runners", notKnown, 0, false, true, true},
		"the machine leaves it":           {"action-runners", notKnown, 0, true, true, false},
		"the machine fails":               {"action-runners", notKnown, 125, true, true, false},
		"podman runs on the host":         {"", notKnown, 0, false, false, false},
		"podman fails for another reason": {"action-runners", "Error: boom", 0, false, false, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			binary, calls, gone := filepath.Join(directory, "podman"), filepath.Join(directory, "calls"), filepath.Join(directory, "gone")
			remove := "touch '" + gone + "'"
			if tc.stays {
				remove = ":"
			}
			script := fmt.Sprintf(`#!/bin/sh
echo "$*" >> '%s'
case "$*" in
  'rm --force --ignore -- '*) echo '%s' >&2; exit 125 ;;
  'ps --all --no-trunc --filter name=^%s$ --format {{.ID}}') [ -e '%s' ] || echo '%s' ;;
  '%s') %s; exit %d ;;
  *) exit 2 ;;
esac
`, calls, tc.failure, testRunner, gone, id, inside, remove, tc.insideExit)
			if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			runtime, err := podman.New(binary, nil)
			if err != nil {
				t.Fatal(err)
			}
			runtime.MachineName = tc.machine
			if err := runtime.Stop(t.Context(), testRunner); (err == nil) != tc.want {
				t.Errorf("Stop = %v, want success %t", err, tc.want)
			}
			recorded, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(recorded), "machine ssh"); got != tc.wantInside {
				t.Errorf("removal inside the machine = %t, want %t; calls:\n%s", got, tc.wantInside, recorded)
			}
		})
	}
}

func TestWaitWatchesTheContainerWithExactArguments(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, r.gated()...)
	gone, err := r.runtime.Wait(context.Background(), testRunner)
	if err != nil {
		t.Fatal(err)
	}
	if isClosed(gone) {
		t.Fatal("the channel is closed before the container is gone")
	}
	r.release(t)
	awaitClosed(t, gone)
	assertSingleCall(t, r, []string{"wait", "--", testRunner})
}

func TestWaitStartFailureNamesTheContainer(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "podman")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runtime, err := podman.New(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	gone, err := runtime.Wait(context.Background(), testRunner)
	if err == nil {
		t.Fatal("Wait succeeded without a podman binary")
	}
	if gone != nil {
		t.Fatal("Wait returned a channel with its error")
	}
	if !strings.Contains(err.Error(), testRunner) {
		t.Fatalf("error %q does not name the container", err)
	}
}

func TestListFiltersOnTheClassLabel(t *testing.T) {
	r := newRig(t, podmantest.Stdout+"=a\nb\n")
	names, err := r.runtime.List(context.Background(), "medium")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b"}; !slices.Equal(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
	want := []string{"ps", "--all", "--filter", "label=action-runner-scaler.class=medium", "--format", "{{.Names}}"}
	assertSingleCall(t, r, want)
}

func TestListParsesTheOutput(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   []string
	}{
		{"two names", "runner-a\nrunner-b\n", []string{"runner-a", "runner-b"}},
		{"no final newline", "runner-a\nrunner-b", []string{"runner-a", "runner-b"}},
		{"empty output", "", nil},
		{"only a newline", "\n", nil},
		{"empty lines", "runner-a\n\n  \nrunner-b\n", []string{"runner-a", "runner-b"}},
		{"carriage returns", "runner-a\r\nrunner-b\r\n", []string{"runner-a", "runner-b"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := newRig(t, podmantest.Stdout+"="+test.output)
			names, err := r.runtime.List(context.Background(), "small")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(names, test.want) {
				t.Fatalf("names = %q, want %q", names, test.want)
			}
		})
	}
}

func TestListFailureIsAnErrorNamingTheClass(t *testing.T) {
	r := newRig(t, podmantest.Exit+"=125", podmantest.Stdout+"=runner-a\n", podmantest.Stderr+"=boom")
	names, err := r.runtime.List(context.Background(), "small")
	if err == nil {
		t.Fatal("List succeeded after a non-zero exit")
	}
	if len(names) != 0 {
		t.Fatalf("names = %q with an error", names)
	}
	if !strings.Contains(err.Error(), "small") {
		t.Fatalf("error %q does not name the class", err)
	}
}

func TestSupervisionCallsUseTheBaseEnvironmentOnly(t *testing.T) {
	t.Setenv("ACTION_RUNNER_SCALER_TEST_LEAK", "leak-0f3a9c71")
	r := newRig(t)
	ctx := context.Background()
	if err := r.runtime.Stop(ctx, testRunner); err != nil {
		t.Fatal(err)
	}
	if _, err := r.runtime.List(ctx, "small"); err != nil {
		t.Fatal(err)
	}
	gone, err := r.runtime.Wait(ctx, testRunner)
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, gone)
	calls := podmantest.ReadCalls(t, r.record)
	if len(calls) != 3 {
		t.Fatalf("got %d calls, want 3", len(calls))
	}
	for _, c := range calls {
		if !slices.Equal(sorted(c.Environment), sorted(r.base)) {
			t.Fatalf("environment of %q = %q, want %q", c.Arguments, sorted(c.Environment), sorted(r.base))
		}
	}
}

func TestOutputRunsTheArgumentsAndReturnsTheStandardOutput(t *testing.T) {
	r := newRig(t, podmantest.Stdout+"=running\n")
	output, err := r.runtime.Output(context.Background(), "machine", "inspect", "--format", "{{.State}}", "vm")
	if err != nil {
		t.Fatal(err)
	}
	if output != "running\n" {
		t.Fatalf("output = %q, want %q", output, "running\n")
	}
	assertSingleCall(t, r, []string{"machine", "inspect", "--format", "{{.State}}", "vm"})
}

func TestOutputFailureCarriesTheErrorOutput(t *testing.T) {
	r := newRig(t, podmantest.Exit+"=125", podmantest.Stderr+"=machine-boom")
	output, err := r.runtime.Output(context.Background(), "machine", "start", "vm")
	if err == nil {
		t.Fatal("Output succeeded after a non-zero exit")
	}
	if output != "" {
		t.Fatalf("output = %q with an error", output)
	}
	if !strings.Contains(err.Error(), "machine-boom") {
		t.Fatalf("error %q lacks the error output", err)
	}
}

func TestOutputFailureNamesTheCommandAndTheCauseOfItsErrorOutput(t *testing.T) {
	stderr := "Cannot connect to Podman on canary-host: dial tcp 10.73.17.10:22: connect: connection refused"
	r := newRig(t, podmantest.Exit+"=125", podmantest.Stderr+"="+stderr)
	_, err := r.runtime.Output(context.Background(), "machine", "start", "canary-vm")
	var command *logging.CommandError
	if !errors.As(err, &command) {
		t.Fatalf("error %v is not a command error", err)
	}
	r.logs.Logger().Error("podman machine start failed", logging.Error(err))
	got := r.logs.Records()[0].Attributes
	if want := "podman machine start: exit status 125: connection_refused"; got["exception.message"].String() != want {
		t.Errorf("exception.message = %v, want %q", got["exception.message"], want)
	}
	for key, value := range got {
		for _, text := range []string{"canary-vm", "canary-host", "10.73.17.10"} {
			if strings.Contains(value.String(), text) {
				t.Errorf("attribute %s holds %q", key, text)
			}
		}
	}
	if !strings.Contains(err.Error(), stderr) {
		t.Errorf("error %q lacks the error output", err)
	}
}

func TestOutputFailureNamesOnlyTheFixedWordsOfTheCommand(t *testing.T) {
	r := newRig(t, podmantest.Exit+"=1")
	for arguments, want := range map[string]string{
		"ps --all --filter label=canary --format {{.Names}}": "podman ps",
		"exec -- canary-runner /bin/cat /sys/fs/cgroup/x":    "podman exec",
		"system check --repair":                              "podman system check",
		"pull registry.invalid/canary:1":                     "podman pull",
		"machine ssh canary-vm date":                         "podman machine ssh",
		"rm --force --ignore -- canary-runner":               "podman rm",
	} {
		_, err := r.runtime.Output(context.Background(), strings.Fields(arguments)...)
		var command *logging.CommandError
		if !errors.As(err, &command) {
			t.Fatalf("error %v of %q is not a command error", err, arguments)
		}
		if got := command.SafeMessage(); got != want {
			t.Errorf("SafeMessage of %q = %q, want %q", arguments, got, want)
		}
	}
}

func TestOutputUsesTheBaseEnvironmentOnly(t *testing.T) {
	t.Setenv("ACTION_RUNNER_SCALER_TEST_LEAK", "leak-0f3a9c71")
	r := newRig(t)
	if _, err := r.runtime.Output(context.Background(), "machine", "stop", "vm"); err != nil {
		t.Fatal(err)
	}
	calls := podmantest.ReadCalls(t, r.record)
	if len(calls) != 1 || !slices.Equal(sorted(calls[0].Environment), sorted(r.base)) {
		t.Fatalf("calls = %v, want one call in the base environment", calls)
	}
}

func assertSingleCall(t *testing.T, r *rig, want []string) {
	t.Helper()
	calls := podmantest.ReadCalls(t, r.record)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if !slices.Equal(calls[0].Arguments, want) {
		t.Fatalf("arguments = %q, want %q", calls[0].Arguments, want)
	}
}

// withEnvironment returns a runtime like the rig's with more variables in the environment of the fake.
func withEnvironment(t *testing.T, r *rig, extra ...string) *podman.Runtime {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := append(slices.Clone(r.base), extra...)
	runtime, err := podman.New(binary, base)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Logger = r.runtime.Logger
	return runtime
}

func TestRunReportsWhenTheMachineStoppedWithoutAnExitCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "podman")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncase \"$1\" in\nrun) kill -KILL $$ ;;\nmachine) echo stopped ;;\nesac\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := &rig{logs: loggingtest.New()}
	var err error
	r.runtime, err = podman.New(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.runtime.MachineName = "test-machine"
	r.runtime.Logger = r.logs.Logger()
	exited, err := r.runtime.Run(context.Background(), runRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	record := r.containerExit(t)
	if code := record.Attributes["process.exit.code"].Int64(); code != -1 {
		t.Errorf("process.exit.code = %d, want -1", code)
	}
	if cause := record.Attributes["runner.exit.cause"].String(); cause != "machine_stopped" {
		t.Errorf("runner.exit.cause = %q, want machine_stopped", cause)
	}
}

func TestRunSignalsOnlineFromRunnerOutput(t *testing.T) {
	r := newRig(t, podmantest.Stdout+"=2026-01-02 15:04:05Z: Listening for Jobs\n")
	request := runRequest(t)
	online := make(chan struct{})
	request.Online = func() { close(online) }
	exited, err := r.runtime.Run(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	select {
	case <-online:
	default:
		t.Fatal("runner output did not signal readiness")
	}
}

func TestMachineStartUsesItsOwnProcessGroupOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("launchd behavior applies to Darwin")
	}
	path := filepath.Join(t.TempDir(), "podman")
	program := "#!/bin/sh\npgid=$(/bin/ps -o pgid= -p $$) || exit 1\necho $$ $pgid\n"
	if err := os.WriteFile(path, []byte(program), 0o700); err != nil {
		t.Fatal(err)
	}
	podmanRuntime, err := podman.New(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	output, err := podmanRuntime.Output(t.Context(), "machine", "start", testMachine)
	if err != nil {
		t.Fatal(err)
	}
	pidAndGroup := strings.Fields(output)
	if len(pidAndGroup) != 2 {
		t.Fatalf("wanted a PID and PGID, got %q", output)
	}
	pid, err := strconv.Atoi(pidAndGroup[0])
	if err != nil || pid <= 1 || pidAndGroup[0] != pidAndGroup[1] {
		t.Errorf("machine start PID and PGID = %q, want the same valid PID", output)
	}
}

func TestMachineStartCancellationLetsPodmanCleanUp(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("applies to the macOS machine process")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "podman")
	script := "#!/bin/sh\ntrap 'touch \"$STATE/cleaned\"; exit 0' TERM\ntouch \"$STATE/ready\"\nwhile :; do /bin/sleep 0.05; done\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := podman.New(program, []string{"STATE=" + dir, "PATH=/usr/bin:/bin"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.Output(ctx, "machine", "start", testMachine)
		done <- err
	}()
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("fake machine start did not set up its cleanup handler")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("start error = %v, want cancellation", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cleaned")); err != nil {
		t.Fatalf("Podman cleanup did not run: %v", err)
	}
}

func TestListDeadFiltersOnTheClassAndTheStatesThatDoNotRun(t *testing.T) {
	r := newRig(t, podmantest.Stdout+"=a\n\nb\n")
	names, err := r.runtime.ListDead(context.Background(), "small")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b"}; !slices.Equal(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
	want := []string{"ps", "--all", "--filter", "label=action-runner-scaler.class=small",
		"--filter", "status=created", "--filter", "status=exited", "--filter", "status=stopped",
		"--format", "{{.Names}}"}
	assertSingleCall(t, r, want)
}

func TestListDeadFailureIsAnError(t *testing.T) {
	r := newRig(t, podmantest.Exit+"=125", podmantest.Stderr+"=boom")
	if names, err := r.runtime.ListDead(context.Background(), "small"); err == nil || len(names) != 0 {
		t.Fatalf("ListDead = %q, %v, want an error and no name", names, err)
	}
}
