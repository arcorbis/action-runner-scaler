package logging_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
)

// panicking indexes past the end of values.
func panicking(values []int, index int) int {
	return values[index]
}

func TestAPanicInAGoroutineWritesOneFatalLineAndExitsWithTwo(t *testing.T) {
	if loggingtest.IsChild(t) {
		logger := loggingtest.StderrLogger(t)
		var wg sync.WaitGroup
		wg.Go(func() {
			defer logging.Recover(logger)
			panicking([]int{1, 2, 3}, 5)
		})
		wg.Wait()
		return
	}
	exit := loggingtest.RunChild(t)
	if exit.Code != 2 {
		t.Fatalf("exit code %d, want 2; stderr: %s", exit.Code, exit.Stderr)
	}
	lines := strings.Split(strings.TrimSpace(exit.Stderr), "\n")
	if len(lines) != 1 {
		t.Fatalf("%d lines on stderr, want 1: %s", len(lines), exit.Stderr)
	}
	var got struct {
		SeverityText string         `json:"severity_text"`
		EventName    string         `json:"event_name"`
		Attributes   map[string]any `json:"attributes"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatalf("line %q is not JSON: %v", lines[0], err)
	}
	if got.SeverityText != "FATAL" || got.EventName != "scaler.panicked" {
		t.Errorf("line = %s %s, want FATAL scaler.panicked", got.SeverityText, got.EventName)
	}
	if got.Attributes["exception.type"] != "runtime.boundsError" {
		t.Errorf("exception.type = %v, want runtime.boundsError", got.Attributes["exception.type"])
	}
	trace, _ := got.Attributes["exception.stacktrace"].(string)
	if !strings.Contains(trace, "logging_test.panicking()\n") {
		t.Errorf("the trace lacks the panicking function: %s", trace)
	}
	for line := range strings.Lines(trace) {
		if !strings.HasPrefix(line, "\t") && strings.Contains(line, "0x") {
			t.Errorf("a function line keeps its argument words: %q", line)
		}
	}
	if _, ok := got.Attributes["exception.message"]; ok {
		t.Errorf("the panic value is written: %v", got.Attributes["exception.message"])
	}
}

func TestRecoverWithoutAPanicDoesNothing(t *testing.T) {
	logger, buffer := newLogger(t)
	func() {
		defer logging.Recover(logger)
	}()
	if buffer.Len() != 0 {
		t.Fatalf("Recover wrote %q without a panic", buffer.String())
	}
}
