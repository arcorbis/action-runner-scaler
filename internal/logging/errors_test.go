package logging_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// errorAttributes writes the error through the handler and returns the attributes of the line.
func errorAttributes(t *testing.T, err error) map[string]any {
	t.Helper()
	logger, buffer := newLogger(t)
	logger.Error("repair step failed", logging.Error(err))
	return decode(t, buffer).attributes(t)
}

// exitError returns an *exec.ExitError whose text names the command that failed.
func exitError(t *testing.T) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit 3").Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("error = %v, want an *exec.ExitError", err)
	}
	return err
}

// safeError vouches for its own text.
type safeError struct{ cause error }

func (e safeError) Error() string       { return "repair refused: " + e.cause.Error() }
func (e safeError) Unwrap() error       { return e.cause }
func (e safeError) SafeMessage() string { return "repair refused" }

func TestAnErrorGivesTheTypeOfItsRootCauseAndItsWholeChain(t *testing.T) {
	err := fmt.Errorf("repair: %w", fmt.Errorf("podman: %w", exitError(t)))
	got := errorAttributes(t, err)
	if got["error.type"] != "*exec.ExitError" || got["exception.type"] != "*exec.ExitError" {
		t.Errorf("types = %v, %v, want *exec.ExitError", got["error.type"], got["exception.type"])
	}
	want := "*fmt.wrapError\n*fmt.wrapError\n*exec.ExitError: exit status 3"
	if got["exception.stacktrace"] != want {
		t.Errorf("exception.stacktrace = %q, want %q", got["exception.stacktrace"], want)
	}
	if got["exception.message"] != "exit status 3" {
		t.Errorf("exception.message = %v, want exit status 3", got["exception.message"])
	}
	if _, ok := got["error"]; ok {
		t.Errorf("the error text is still written: %v", got["error"])
	}
}

func TestTheTypeOfAnErrorIsItsErrorType(t *testing.T) {
	err := fmt.Errorf("repair: %w", exitError(t))
	if got := logging.ErrorType(err); got != "*exec.ExitError" {
		t.Errorf("ErrorType = %q, want *exec.ExitError", got)
	}
	if got, want := logging.ErrorType(err), errorAttributes(t, err)["error.type"]; got != want {
		t.Errorf("ErrorType = %q, want the error.type of the line, %v", got, want)
	}
	if got := logging.ErrorType(safeError{exitError(t)}); got != "*exec.ExitError" {
		t.Errorf("ErrorType = %q, want *exec.ExitError", got)
	}
	if got := logging.ErrorType(safeError{}); got != "logging_test.safeError" {
		t.Errorf("ErrorType = %q, want logging_test.safeError for an error without a cause", got)
	}
}

func TestTheRootCauseOfAJoinIsTheRootCauseOfItsFirstMember(t *testing.T) {
	for _, err := range []error{
		errors.Join(fmt.Errorf("first: %w", syscall.ECONNREFUSED), exitError(t)),
		fmt.Errorf("both: %w and %w", fmt.Errorf("first: %w", syscall.ECONNREFUSED), exitError(t)),
		fmt.Errorf("outer: %w", errors.Join(nil, syscall.ECONNREFUSED)),
	} {
		if got := errorAttributes(t, err)["error.type"]; got != "syscall.Errno" {
			t.Errorf("error.type of %v = %v, want syscall.Errno", err, got)
		}
	}
}

func TestTheMembersOfAJoinAreJoinedBySemicolons(t *testing.T) {
	err := fmt.Errorf("outer: %w", errors.Join(fmt.Errorf("first: %w", exitError(t)), errors.New("unlisted"), io.EOF))
	if got := errorAttributes(t, err)["exception.message"]; got != "exit status 3; EOF" {
		t.Errorf("exception.message = %v, want %q", got, "exit status 3; EOF")
	}
}

func TestTheMessageOfAnExitErrorWrappedTwiceIsItsProcessState(t *testing.T) {
	killed := exec.Command("sh", "-c", "kill -KILL $$").Run()
	for err, want := range map[error]string{
		fmt.Errorf("a: %w", fmt.Errorf("b: %w", exitError(t))): "exit status 3",
		fmt.Errorf("a: %w", fmt.Errorf("b: %w", killed)):       "signal: killed",
	} {
		if got := errorAttributes(t, err)["exception.message"]; got != want {
			t.Errorf("exception.message = %v, want %q", got, want)
		}
	}
}

func TestAWrappedErrnoGivesItsTextAndItsType(t *testing.T) {
	got := errorAttributes(t, fmt.Errorf("dial canary-host: %w", syscall.ECONNREFUSED))
	if got["exception.message"] != "connection refused" || got["error.type"] != "syscall.Errno" {
		t.Errorf("exception.message, error.type = %v, %v, want connection refused, syscall.Errno", got["exception.message"], got["error.type"])
	}
}

func TestEachWellKnownErrorHasAFixedMessage(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("a: %w", context.Canceled):                                                       "context canceled",
		fmt.Errorf("a: %w", context.DeadlineExceeded):                                               "context deadline exceeded",
		&exec.Error{Name: "/home/canary/bin/podman", Err: exec.ErrNotFound}:                         "executable not found",
		&exec.Error{Name: "/home/canary/bin/podman", Err: fs.ErrPermission}:                         "permission denied",
		&fs.PathError{Op: "open", Path: "/home/canary/key.pem", Err: syscall.ENOENT}:                "open: no such file or directory",
		&fs.PathError{Op: "stat", Path: "/home/canary/key.pem", Err: fs.ErrNotExist}:                "stat: file does not exist",
		os.NewSyscallError("connect", syscall.ECONNREFUSED):                                         "connect: connection refused",
		fmt.Errorf("read canary-host: %w", io.EOF):                                                  "EOF",
		fmt.Errorf("read canary-host: %w", io.ErrUnexpectedEOF):                                     "unexpected EOF",
		safeError{cause: fmt.Errorf("w: %w", fmt.Errorf("v: %w", exitError(t)))}:                    "repair refused: exit status 3",
		fmt.Errorf("outer: %w", safeError{cause: &fs.PathError{Op: "open", Err: fs.ErrPermission}}): "repair refused: open: permission denied",
	} {
		if got := errorAttributes(t, err)["exception.message"]; got != want {
			t.Errorf("exception.message of %T = %v, want %q", err, got, want)
		}
	}
}

func TestAnErrorWithoutASafePartWritesNoMessage(t *testing.T) {
	for _, err := range []error{errors.New("canary"), fmt.Errorf("a: %w", errors.New("b")), link{cause: errors.New("c")}} {
		if got, ok := errorAttributes(t, err)["exception.message"]; ok {
			t.Errorf("exception.message of %v = %v, want none", err, got)
		}
		for _, attribute := range logging.Error(err).Value.Group() {
			if attribute.Key == "exception.message" {
				t.Errorf("the attributes of %v hold an exception.message, %q", err, attribute.Value)
			}
		}
	}
}

func TestNoHostAddressURLOrPathReachesAnAttribute(t *testing.T) {
	hidden := []string{"canary-host", "10.73.17.10", "8443", "https://", "/v1/canary", "/home/canary", "key.pem"}
	address := &net.TCPAddr{IP: net.ParseIP("10.73.17.10"), Port: 8443}
	operation := &net.OpError{Op: "dial", Net: "tcp", Source: address, Addr: address, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	request := &url.Error{Op: "Get", URL: "https://canary-host.example:8443/v1/canary", Err: operation}
	path := &fs.PathError{Op: "open", Path: "/home/canary/key.pem", Err: syscall.EACCES}
	err := fmt.Errorf("listener canary-host 10.73.17.10: %w", errors.Join(request, fmt.Errorf("key /home/canary/key.pem: %w", path)))
	logger, buffer := newLogger(t)
	logger.Error("repair step failed", logging.Error(err))
	got := decode(t, buffer).attributes(t)
	if want := "Get: dial: connect: connection refused; open: permission denied"; got["exception.message"] != want {
		t.Errorf("exception.message = %v, want %q", got["exception.message"], want)
	}
	trace := "*fmt.wrapError\n*errors.joinError\n  - *url.Error: Get\n    *net.OpError: dial\n    *os.SyscallError: connect\n" +
		"    syscall.Errno: connection refused\n  - *fmt.wrapError\n    *fs.PathError: open\n    syscall.Errno: permission denied"
	if got["exception.stacktrace"] != trace {
		t.Errorf("exception.stacktrace = %q, want %q", got["exception.stacktrace"], trace)
	}
	for _, text := range hidden {
		if strings.Contains(buffer.String(), text) {
			t.Errorf("the line holds %q: %s", text, buffer.String())
		}
	}
}

func TestTheMessageOfAnUnlistedTypeIsNeverWritten(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Error("repair step failed", logging.Error(fmt.Errorf("token=canary %w", errors.New("/home/canary"))))
	for _, text := range []string{"token=canary", "/home/canary"} {
		if strings.Contains(buffer.String(), text) {
			t.Errorf("the line holds %q: %s", text, buffer.String())
		}
	}
}

func TestEachMemberOfAJoinGetsItsOwnChain(t *testing.T) {
	err := errors.Join(fmt.Errorf("first: %w", exitError(t)), errors.New("second"))
	got := errorAttributes(t, err)
	want := "*errors.joinError\n  - *fmt.wrapError\n    *exec.ExitError: exit status 3\n  - *errors.errorString"
	if got["exception.stacktrace"] != want {
		t.Errorf("exception.stacktrace = %q, want %q", got["exception.stacktrace"], want)
	}
}

func TestAJoinInsideAChainIsIndentedUnderItsWrapper(t *testing.T) {
	err := fmt.Errorf("outer: %w", errors.Join(errors.New("a"), errors.Join(errors.New("b"), errors.New("c"))))
	got := errorAttributes(t, err)
	want := "*fmt.wrapError\n*errors.joinError\n  - *errors.errorString\n  - *errors.joinError\n      - *errors.errorString\n      - *errors.errorString"
	if got["exception.stacktrace"] != want {
		t.Errorf("exception.stacktrace = %q, want %q", got["exception.stacktrace"], want)
	}
}

func TestASafeTypeWritesItsOwnMessageOnly(t *testing.T) {
	got := errorAttributes(t, safeError{cause: errors.New("token=canary")})
	if got["exception.message"] != "repair refused" {
		t.Errorf("exception.message = %v, want repair refused", got["exception.message"])
	}
	want := "logging_test.safeError: repair refused\n*errors.errorString"
	if got["exception.stacktrace"] != want {
		t.Errorf("exception.stacktrace = %q, want %q", got["exception.stacktrace"], want)
	}
}

func TestASafeTypeInsideTheChainWritesItsMessageOnItsLine(t *testing.T) {
	got := errorAttributes(t, fmt.Errorf("outer: %w", safeError{cause: errors.New("inner")}))
	if got["exception.message"] != "repair refused" {
		t.Errorf("exception.message = %v, want repair refused", got["exception.message"])
	}
	want := "*fmt.wrapError\nlogging_test.safeError: repair refused\n*errors.errorString"
	if got["exception.stacktrace"] != want {
		t.Errorf("exception.stacktrace = %q, want %q", got["exception.stacktrace"], want)
	}
}

// link wraps a cause without building a message of its own, so a deep chain costs no quadratic copying.
type link struct{ cause error }

func (l link) Error() string { return "link" }
func (l link) Unwrap() error { return l.cause }

// deepError wraps an error depth times.
func deepError(depth int) error {
	err := errors.New("root")
	for range depth {
		err = link{cause: err}
	}
	return err
}

func TestATraceAbove256KiBKeepsItsFirstAndLastLines(t *testing.T) {
	const limit = 256 << 10
	err := deepError(20_000)
	trace := errorAttributes(t, err)["exception.stacktrace"].(string)
	if len(trace) > limit {
		t.Fatalf("trace of %d bytes, want at most %d", len(trace), limit)
	}
	lines := strings.Split(trace, "\n")
	if lines[0] != "logging_test.link" || lines[len(lines)-1] != "*errors.errorString" {
		t.Errorf("first and last lines = %q, %q", lines[0], lines[len(lines)-1])
	}
	kept := strings.Count(trace, "logging_test.link")
	omitted := fmt.Sprintf("[… %d frames omitted …]", 20_000-kept)
	if strings.Count(trace, "frames omitted") != 1 || !strings.Contains(trace, omitted) {
		t.Errorf("the trace lacks the line %q", omitted)
	}
	if limit-len(trace) > 128 {
		t.Errorf("trace of %d bytes leaves %d bytes of the limit unused", len(trace), limit-len(trace))
	}
}

// padded is a safe error whose message has the given length.
type padded struct{ length int }

func (p padded) Error() string       { return p.SafeMessage() }
func (p padded) SafeMessage() string { return strings.Repeat("x", p.length) }

// tracedTo returns a chain of link wrappers around a padded root whose trace is size bytes.
func tracedTo(size int) error {
	const depth = 1000
	// The root line is "logging_test.padded: " and the padding; each wrapper line is 18 bytes with its newline.
	var err error = padded{length: size - depth*18 - len("logging_test.padded: ")}
	for range depth {
		err = link{cause: err}
	}
	return err
}

func TestATraceAtTheLimitIsKeptWholeAndOneByteMoreIsCut(t *testing.T) {
	const limit = 256 << 10
	whole := errorAttributes(t, tracedTo(limit))["exception.stacktrace"].(string)
	if len(whole) != limit || strings.Contains(whole, "omitted") {
		t.Fatalf("a trace of %d bytes was cut", limit)
	}
	cut := errorAttributes(t, tracedTo(limit+1))["exception.stacktrace"].(string)
	if !strings.Contains(cut, "omitted") {
		t.Fatalf("a trace of %d bytes was kept whole", limit+1)
	}
}

func TestANilErrorGivesNoAttribute(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Error("repair step failed", logging.Error(nil))
	for key := range decode(t, buffer).attributes(t) {
		if strings.HasPrefix(key, "error.") || strings.HasPrefix(key, "exception.") {
			t.Errorf("a nil error wrote %s", key)
		}
	}
}
