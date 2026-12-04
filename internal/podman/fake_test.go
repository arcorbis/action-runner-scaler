package podman

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// The test binary stands in for podman: it re-executes itself with fakeSwitch set in the environment.
const (
	fakeSwitch = "ACTION_RUNNER_SCALER_FAKE_PODMAN"
	// fakeRecord is the file that receives one JSON line per call, with its arguments and environment.
	fakeRecord = "ACTION_RUNNER_SCALER_FAKE_RECORD"
	// fakeGate is a file the fake waits for before it exits.
	fakeGate = "ACTION_RUNNER_SCALER_FAKE_GATE"
	// fakeDone is a file the fake creates when it leaves the gate and exits by itself.
	fakeDone   = "ACTION_RUNNER_SCALER_FAKE_DONE"
	fakeStdout = "ACTION_RUNNER_SCALER_FAKE_STDOUT"
	fakeStderr = "ACTION_RUNNER_SCALER_FAKE_STDERR"
	fakeExit   = "ACTION_RUNNER_SCALER_FAKE_EXIT"

	gateLimit = 30 * time.Second
)

type call struct {
	Arguments   []string
	Environment []string
}

func TestMain(m *testing.M) {
	if os.Getenv(fakeSwitch) != "" {
		os.Exit(fake())
	}
	os.Exit(m.Run())
}

func fake() int {
	if path := os.Getenv(fakeRecord); path != "" {
		line, err := json.Marshal(call{Arguments: os.Args[1:], Environment: os.Environ()})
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
	if gate := os.Getenv(fakeGate); gate != "" {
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
	if done := os.Getenv(fakeDone); done != "" {
		if err := os.WriteFile(done, nil, 0o600); err != nil {
			return 94
		}
	}
	fmt.Fprint(os.Stdout, os.Getenv(fakeStdout))
	fmt.Fprint(os.Stderr, os.Getenv(fakeStderr))
	code, _ := strconv.Atoi(os.Getenv(fakeExit))
	return code
}

func readCalls(t *testing.T, path string) []call {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var calls []call
	for _, line := range splitLines(string(content)) {
		var c call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

func splitLines(text string) []string {
	var lines []string
	start := 0
	for i := range text {
		if text[i] == '\n' {
			if i > start {
				lines = append(lines, text[start:i])
			}
			start = i + 1
		}
	}
	return lines
}
