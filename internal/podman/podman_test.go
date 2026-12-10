package podman

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
)

const (
	sentinel   = "sentinel-jit-0f3a9c71"
	testRunner = "mac-mini-small-abcdef012345"
	waitLimit  = 30 * time.Second
)

var _ scaler.Runtime = (*Runtime)(nil)

type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

type rig struct {
	runtime *Runtime
	base    []string
	record  string
	gate    string
	done    string
	logs    *syncBuffer
}

// newRig returns a runtime whose podman is the fake. Each pair of extra holds a variable of the fake's environment.
func newRig(t *testing.T, extra ...string) *rig {
	t.Helper()
	directory := t.TempDir()
	r := &rig{
		record: filepath.Join(directory, "record"),
		gate:   filepath.Join(directory, "gate"),
		done:   filepath.Join(directory, "done"),
		logs:   &syncBuffer{},
	}
	r.base = []string{
		"PATH=/usr/bin",
		"HOME=/home/runner-host",
		"XDG_RUNTIME_DIR=/run/user/1000",
		fakeSwitch + "=1",
		fakeRecord + "=" + r.record,
	}
	r.base = append(r.base, extra...)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r.runtime, err = New(binary, r.base)
	if err != nil {
		t.Fatal(err)
	}
	r.runtime.Logger = slog.New(slog.NewTextHandler(r.logs, nil))
	return r
}

// gated returns the extra variables that hold the fake at its gate, until release.
func (r *rig) gated() []string {
	return []string{fakeGate + "=" + r.gate, fakeDone + "=" + r.done}
}

func (r *rig) release(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(r.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func invocation() containerspec.Invocation {
	return containerspec.Invocation{
		Arguments:   []string{"run", "--rm", "--name", testRunner, "--env", "ACTIONS_RUNNER_INPUT_JITCONFIG", "registry.invalid/runner:1", "/home/runner/bin/Runner.Listener", "run"},
		Environment: []string{"ACTIONS_RUNNER_INPUT_JITCONFIG=" + sentinel},
	}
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
	want := invocation()
	exited, err := r.runtime.Run(context.Background(), want)
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	calls := readCalls(t, r.record)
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
	want := invocation()
	exited, err := r.runtime.Run(context.Background(), want)
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	got := readCalls(t, r.record)[0].Environment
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
	bare, err := New(binary, []string{fakeSwitch + "=1", fakeRecord + "=" + r.record})
	if err != nil {
		t.Fatal(err)
	}
	exited, err := bare.Run(context.Background(), invocation())
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	want := []string{fakeSwitch + "=1", fakeRecord + "=" + r.record, "ACTIONS_RUNNER_INPUT_JITCONFIG=" + sentinel}
	if got := readCalls(t, r.record)[0].Environment; !slices.Equal(sorted(got), sorted(want)) {
		t.Fatalf("environment = %q, want %q", sorted(got), sorted(want))
	}
}

func TestRunDoesNotChangeTheBaseEnvironment(t *testing.T) {
	r := newRig(t)
	before := slices.Clone(r.base)
	for range 2 {
		exited, err := r.runtime.Run(context.Background(), invocation())
		if err != nil {
			t.Fatal(err)
		}
		awaitClosed(t, exited)
	}
	for _, c := range readCalls(t, r.record) {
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
	exited, err := r.runtime.Run(context.Background(), invocation())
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
	exited, err := r.runtime.Run(ctx, invocation())
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	r.release(t)
	awaitClosed(t, exited)
	if _, err := os.Stat(r.done); err != nil {
		t.Fatalf("the container did not outlive its context: %v", err)
	}
	if logs := r.logs.String(); !strings.Contains(logs, "exit_code=0") {
		t.Fatalf("logs = %q, want exit_code=0", logs)
	}
}

func TestRunLogsTheExitCodeWithTheRunnerName(t *testing.T) {
	r := newRig(t)
	r.runtime = withEnvironment(t, r, fakeExit+"=3")
	exited, err := r.runtime.Run(context.Background(), invocation())
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	logs := r.logs.String()
	for _, want := range []string{"name=" + testRunner, "exit_code=3"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs = %q, want %q", logs, want)
		}
	}
	if strings.Contains(logs, sentinel) {
		t.Fatalf("logs hold the JIT value: %q", logs)
	}
}

func TestRunDiscardsTheOutput(t *testing.T) {
	stdoutReader, stdoutWriter := pipe(t)
	stderrReader, stderrWriter := pipe(t)
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutWriter, stderrWriter
	restore := func() { os.Stdout, os.Stderr = stdout, stderr }
	defer restore()
	r := newRig(t)
	r.runtime = withEnvironment(t, r, fakeStdout+"=output-0f3a9c71", fakeStderr+"=error-0f3a9c71")
	exited, err := r.runtime.Run(context.Background(), invocation())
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
	runtime, err := New(path, []string{"PATH=/usr/bin"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	exited, err := runtime.Run(context.Background(), invocation())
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
			runtime, err := New(test.path, nil)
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
	if _, err := New(relative, nil); err == nil || !strings.Contains(err.Error(), relative) {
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
	runtime, err := New(binary, environment)
	if err != nil {
		t.Fatal(err)
	}
	environment[0] = "PATH=/changed"
	exited, err := runtime.Run(context.Background(), invocation())
	if err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, exited)
	if got := readCalls(t, r.record)[0].Environment; !slices.Contains(got, r.base[0]) {
		t.Fatalf("environment = %q, want %q kept", got, r.base[0])
	}
}

func TestChildEnvironmentIsNeverNil(t *testing.T) {
	runtime, err := New(os.Args[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.childEnvironment(nil) == nil {
		t.Fatal("an empty environment is nil: the child would inherit the scaler's")
	}
}

func TestNewAcceptsAnExecutable(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(binary, nil); err != nil {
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
	r.runtime = withEnvironment(t, r, fakeExit+"=125", fakeStderr+"=boom")
	err := r.runtime.Stop(context.Background(), testRunner)
	if err == nil {
		t.Fatal("Stop succeeded after a non-zero exit")
	}
	if !strings.Contains(err.Error(), testRunner) {
		t.Fatalf("error %q does not name the container", err)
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
	runtime, err := New(path, nil)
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
	r := newRig(t, fakeStdout+"=a\nb\n")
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
			r := newRig(t, fakeStdout+"="+test.output)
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
	r := newRig(t, fakeExit+"=125", fakeStdout+"=runner-a\n", fakeStderr+"=boom")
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
	calls := readCalls(t, r.record)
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
	r := newRig(t, fakeStdout+"=running\n")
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
	r := newRig(t, fakeExit+"=125", fakeStderr+"=machine-boom")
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

func TestOutputUsesTheBaseEnvironmentOnly(t *testing.T) {
	t.Setenv("ACTION_RUNNER_SCALER_TEST_LEAK", "leak-0f3a9c71")
	r := newRig(t)
	if _, err := r.runtime.Output(context.Background(), "machine", "stop", "vm"); err != nil {
		t.Fatal(err)
	}
	calls := readCalls(t, r.record)
	if len(calls) != 1 || !slices.Equal(sorted(calls[0].Environment), sorted(r.base)) {
		t.Fatalf("calls = %v, want one call in the base environment", calls)
	}
}

func assertSingleCall(t *testing.T, r *rig, want []string) {
	t.Helper()
	calls := readCalls(t, r.record)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if !slices.Equal(calls[0].Arguments, want) {
		t.Fatalf("arguments = %q, want %q", calls[0].Arguments, want)
	}
}

// withEnvironment returns a runtime like the rig's with more variables in the environment of the fake.
func withEnvironment(t *testing.T, r *rig, extra ...string) *Runtime {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := append(slices.Clone(r.base), extra...)
	runtime, err := New(binary, base)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Logger = r.runtime.Logger
	return runtime
}

func TestCPUSetInspectsTheContainerWithExactArguments(t *testing.T) {
	r := newRig(t, fakeStdout+"=2,3\n")
	cpus, err := r.runtime.CPUSet(context.Background(), testRunner)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{2, 3}; !slices.Equal(cpus, want) {
		t.Fatalf("cpus = %v, want %v", cpus, want)
	}
	assertSingleCall(t, r, []string{"inspect", "--format", "{{.HostConfig.CpusetCpus}}", "--", testRunner})
}

func TestCPUSetFailureNamesTheContainer(t *testing.T) {
	r := newRig(t, fakeExit+"=125", fakeStderr+"=boom")
	if _, err := r.runtime.CPUSet(context.Background(), testRunner); err == nil || !strings.Contains(err.Error(), testRunner) {
		t.Fatalf("error = %v, want one naming the container", err)
	}
}

func TestCPUSetRefusesAnEmptyOutput(t *testing.T) {
	r := newRig(t, fakeStdout+"=\n")
	if _, err := r.runtime.CPUSet(context.Background(), testRunner); err == nil || !strings.Contains(err.Error(), testRunner) {
		t.Fatalf("error = %v, want one naming the container", err)
	}
}

func TestHostCPUsReadsThePodmanInfo(t *testing.T) {
	r := newRig(t, fakeStdout+"=6\n")
	cpus, err := r.runtime.HostCPUs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cpus != 6 {
		t.Fatalf("cpus = %d, want 6", cpus)
	}
	assertSingleCall(t, r, []string{"info", "--format", "{{.Host.CPUs}}"})
}

func TestHostCPUsRefusesABadOutput(t *testing.T) {
	for _, output := range []string{"", "abc", "0", "-3", "2 3"} {
		r := newRig(t, fakeStdout+"="+output)
		if _, err := r.runtime.HostCPUs(context.Background()); err == nil {
			t.Errorf("HostCPUs accepted the output %q", output)
		}
	}
}

func TestHostCPUsFailureIsAnError(t *testing.T) {
	r := newRig(t, fakeExit+"=125", fakeStdout+"=6\n")
	if _, err := r.runtime.HostCPUs(context.Background()); err == nil {
		t.Fatal("HostCPUs succeeded after a non-zero exit")
	}
}

func TestParseCPUSet(t *testing.T) {
	good := []struct {
		text string
		want []int
	}{
		{"0", []int{0}},
		{"2,3,4", []int{2, 3, 4}},
		{"2-4", []int{2, 3, 4}},
		{"0-1,3", []int{0, 1, 3}},
		{" 3 \n", []int{3}},
		{"4,2", []int{2, 4}},
		{"1,1", []int{1}},
		{"2-2", []int{2}},
	}
	for _, c := range good {
		got, err := parseCPUSet(c.text)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("parseCPUSet(%q) = %v, %v, want %v", c.text, got, err, c.want)
		}
	}
	for _, text := range []string{"", "  ", "abc", "1,", ",1", "1,,2", "4-2", "-1", "1-", "a-b", "1-2-3", "0x1", "1.5", "99999999999999999999", "0-99999999", "+1"} {
		if got, err := parseCPUSet(text); err == nil {
			t.Errorf("parseCPUSet(%q) = %v, want an error", text, got)
		}
	}
}
