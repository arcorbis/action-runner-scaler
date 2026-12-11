package runner_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

const jitSentinel = "sentinel-jit-0f3a9c71"

func testRequest(t *testing.T) runner.Request {
	t.Helper()
	class, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	return runner.Request{Name: "host-small-0123abcd", Class: class, Image: "registry.invalid/runner:1", JITConfig: jitSentinel}
}

func TestARequestNeverPrintsItsJITConfiguration(t *testing.T) {
	request := testRequest(t)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		printed := fmt.Sprintf(verb, request)
		if strings.Contains(printed, jitSentinel) {
			t.Fatalf("%s prints the JIT configuration: %s", verb, printed)
		}
	}
	if printed := fmt.Sprint(request); !strings.Contains(printed, request.Name) {
		t.Fatalf("the request prints without its name: %s", printed)
	}
}

func TestARequestNeverLogsItsJITConfiguration(t *testing.T) {
	request := testRequest(t)
	var text, json bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("run", "request", request)
	slog.New(slog.NewJSONHandler(&json, nil)).Info("run", "request", request)
	for _, logs := range []string{text.String(), json.String()} {
		if strings.Contains(logs, jitSentinel) {
			t.Fatalf("the log holds the JIT configuration: %s", logs)
		}
		if !strings.Contains(logs, request.Name) {
			t.Fatalf("the log lacks the runner name: %s", logs)
		}
	}
}
