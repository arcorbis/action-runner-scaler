package podmantest

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary stands in for podman: Main re-executes it as the fake when Switch is set in its environment.
const (
	Switch = "ACTION_RUNNER_SCALER_FAKE_PODMAN"
	// Record is the file that receives one JSON line per call, with its arguments and environment.
	Record = "ACTION_RUNNER_SCALER_FAKE_RECORD"
	// Gate is a file the fake waits for before it exits.
	Gate = "ACTION_RUNNER_SCALER_FAKE_GATE"
	// Done is a file the fake creates when it leaves the gate and exits by itself.
	Done = "ACTION_RUNNER_SCALER_FAKE_DONE"
	// Stdout and Stderr are written to the output streams; Exit is the exit code.
	Stdout = "ACTION_RUNNER_SCALER_FAKE_STDOUT"
	Stderr = "ACTION_RUNNER_SCALER_FAKE_STDERR"
	Exit   = "ACTION_RUNNER_SCALER_FAKE_EXIT"

	gateLimit = 30 * time.Second
)

// Call is one recorded run of the fake.
type Call struct {
	Arguments   []string
	Environment []string
}

// Main runs the fake when the test binary was started as podman, and the tests otherwise. A TestMain calls it.
func Main(m *testing.M) {
	if os.Getenv(Switch) != "" {
		os.Exit(fake())
	}
	os.Exit(m.Run())
}

func fake() int {
	if path := os.Getenv(Record); path != "" {
		line, err := json.Marshal(Call{Arguments: os.Args[1:], Environment: os.Environ()})
		if err != nil {
			return 90
		}
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return 91
		}
		_, err = fmt.Fprintf(file, "%s\n", line)
		if closeErr := file.Close(); err != nil || closeErr != nil {
			return 92
		}
	}
	if gate := os.Getenv(Gate); gate != "" {
		deadline := time.Now().Add(gateLimit)
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return 93
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if done := os.Getenv(Done); done != "" {
		if err := os.WriteFile(done, nil, 0o600); err != nil {
			return 94
		}
	}
	fmt.Fprint(os.Stdout, os.Getenv(Stdout))
	fmt.Fprint(os.Stderr, os.Getenv(Stderr))
	code, _ := strconv.Atoi(os.Getenv(Exit))
	return code
}

// ReadCalls returns the calls recorded in the file at path.
func ReadCalls(t testing.TB, path string) []Call {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var calls []Call
	for line := range strings.SplitSeq(string(content), "\n") {
		if line == "" {
			continue
		}
		var c Call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}
