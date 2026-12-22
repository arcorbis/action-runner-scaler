package logging_test

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// exitStatus returns an *exec.ExitError of the given exit code.
func exitStatus(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("error = %v, want an *exec.ExitError", err)
	}
	return err
}

const commandDetail = "Cannot connect to Podman on canary-host: dial tcp 10.73.17.10:22: connect: connection refused"

func TestACommandErrorNamesTheCommandTheExitAndTheClassifiedCause(t *testing.T) {
	exit := exitStatus(t, 125)
	err := fmt.Errorf("list containers of class small: %w", &logging.CommandError{
		Program: "podman", Verb: "ps", Cause: logging.ExitConnectionRefused, Detail: commandDetail, Err: exit,
	})
	logger, buffer := newLogger(t)
	logger.Error("repair step failed", logging.Error(err))
	got := decode(t, buffer).attributes(t)
	if want := "podman ps: exit status 125: connection_refused"; got["exception.message"] != want {
		t.Errorf("exception.message = %v, want %q", got["exception.message"], want)
	}
	if got["error.type"] != "*exec.ExitError" {
		t.Errorf("error.type = %v, want *exec.ExitError", got["error.type"])
	}
	trace := "*fmt.wrapError\n*logging.CommandError: podman ps: connection_refused\n*exec.ExitError: exit status 125"
	if got["exception.stacktrace"] != trace {
		t.Errorf("exception.stacktrace = %q, want %q", got["exception.stacktrace"], trace)
	}
	for _, text := range []string{"canary-host", "10.73.17.10", "Cannot connect"} {
		if strings.Contains(buffer.String(), text) {
			t.Errorf("the line holds %q: %s", text, buffer.String())
		}
	}
	if !errors.Is(err, exit) {
		t.Error("the command error hides its cause from errors.Is")
	}
}

func TestACommandErrorKeepsTheTextOfItsCauseAndItsErrorOutput(t *testing.T) {
	exit := exitStatus(t, 125)
	err := &logging.CommandError{Program: "podman", Verb: "ps", Cause: logging.ExitConnectionRefused, Detail: commandDetail, Err: exit}
	if want := "exit status 125: " + commandDetail; err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
	bare := &logging.CommandError{Program: "podman", Verb: "ps", Cause: logging.ExitUnknown, Err: exit}
	if bare.Error() != "exit status 125" {
		t.Errorf("Error() = %q, want exit status 125", bare.Error())
	}
}

func TestACommandErrorLeavesOutAnUnknownCauseAndAnEmptyVerb(t *testing.T) {
	for err, want := range map[error]string{
		&logging.CommandError{Program: "tart", Verb: "clone", Cause: logging.ExitUnknown, Err: exitStatus(t, 1)}: "tart clone: exit status 1",
		&logging.CommandError{Program: "tart", Cause: logging.ExitNetwork, Err: exitStatus(t, 1)}:                "tart: exit status 1: network",
	} {
		if got := errorAttributes(t, err)["exception.message"]; got != want {
			t.Errorf("exception.message = %v, want %q", got, want)
		}
	}
}

func TestTheVerbOfACommandIsItsLeadingFixedWords(t *testing.T) {
	words := []string{"machine", "start", "stop", "ps", "exec", "system", "check"}
	for arguments, want := range map[string]string{
		"machine start canary-vm":        "machine start",
		"machine stop start":             "machine stop",
		"ps --all --filter label=canary": "ps",
		"exec -- canary /bin/cat":        "exec",
		"system check --repair":          "system check",
		"canary-vm ps":                   "",
		"":                               "",
	} {
		if got := logging.CommandVerb(strings.Fields(arguments), words); got != want {
			t.Errorf("CommandVerb(%q) = %q, want %q", arguments, got, want)
		}
	}
}

func TestTheMessageOfAnErrorIsItsSafeParts(t *testing.T) {
	err := fmt.Errorf("stop container private-host-small-deadbeef: %w", &logging.CommandError{
		Program: "podman", Verb: "rm", Cause: logging.ExitContainerNotKnown, Detail: commandDetail, Err: exitStatus(t, 125),
	})
	if got, want := logging.Message(err), "podman rm: exit status 125: container_not_known"; got != want {
		t.Errorf("Message = %q, want %q", got, want)
	}
	if got := logging.Message(errors.New("private backend detail")); got != "" {
		t.Errorf("Message of an unsafe error = %q, want none", got)
	}
	if got := logging.Message(nil); got != "" {
		t.Errorf("Message(nil) = %q, want none", got)
	}
}
