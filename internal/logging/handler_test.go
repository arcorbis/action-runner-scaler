package logging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

const repositoryModule = "github.com/arcorbis/action-runner-scaler"

// testMainPC is a program counter inside the main function of the test binary.
var testMainPC uintptr

func TestMain(m *testing.M) {
	callers := make([]uintptr, 2)
	if runtime.Callers(1, callers) == 2 {
		testMainPC = callers[1]
	}
	os.Exit(m.Run())
}

// line is one decoded log line.
type line map[string]any

// newLogger returns a logger over a fresh buffer, with a resource of fixed values.
func newLogger(t *testing.T) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	var buffer bytes.Buffer
	return slog.New(logging.NewHandler(&buffer, fixedResource(t), nil)), &buffer
}

// decode returns the single line of the buffer, and fails when the buffer holds another number of lines.
func decode(t *testing.T, buffer *bytes.Buffer) line {
	t.Helper()
	text := buffer.String()
	if strings.Count(text, "\n") != 1 || !strings.HasSuffix(text, "\n") {
		t.Fatalf("output is not one line: %q", text)
	}
	var decoded line
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("line %q is not JSON: %v", text, err)
	}
	return decoded
}

func (l line) attributes(t *testing.T) map[string]any {
	t.Helper()
	attributes, ok := l["attributes"].(map[string]any)
	if !ok {
		t.Fatalf("line has no attributes object: %v", l)
	}
	return attributes
}

// handle writes one record of the level straight through the handler, past its minimum level.
func handle(t *testing.T, level slog.Level, at time.Time, pc uintptr) line {
	t.Helper()
	var buffer bytes.Buffer
	handler := logging.NewHandler(&buffer, fixedResource(t), nil)
	if err := handler.Handle(context.Background(), slog.NewRecord(at, level, "something happened", pc)); err != nil {
		t.Fatal(err)
	}
	return decode(t, &buffer)
}

func TestAnInfoLineFollowsTheDataModel(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.With("event_name", "runner.started").Info("runner started", slog.String("runner.name", "mac-mini-small-aaaaaaaa"), slog.Int("runner.count", 3))
	got := decode(t, buffer)
	if got["severity_text"] != "INFO" || got["severity_number"] != float64(9) {
		t.Errorf("severity = %v %v, want INFO 9", got["severity_text"], got["severity_number"])
	}
	if got["body"] != "runner started" || got["event_name"] != "runner.started" {
		t.Errorf("body and event_name = %v, %v", got["body"], got["event_name"])
	}
	want := map[string]any{"runner.name": "mac-mini-small-aaaaaaaa", "runner.count": float64(3)}
	if attributes := got.attributes(t); !reflect.DeepEqual(attributes, want) {
		t.Errorf("attributes = %v, want %v", attributes, want)
	}
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{9}Z$`).MatchString(got["timestamp"].(string)) {
		t.Errorf("timestamp = %v, want RFC 3339 in UTC with nanoseconds", got["timestamp"])
	}
	for _, key := range []string{"time", "level", "msg", "source"} {
		if _, ok := got[key]; ok {
			t.Errorf("line holds %q: %v", key, got)
		}
	}
}

func TestTheTimestampIsInUTCWithNanoseconds(t *testing.T) {
	cases := map[string]time.Time{
		"2026-12-10T08:14:03.123456789Z": time.Date(2026, 12, 10, 3, 14, 3, 123456789, time.FixedZone("Toronto", -5*3600)),
		"2026-12-10T08:14:03.000000000Z": time.Date(2026, 12, 10, 8, 14, 3, 0, time.UTC),
	}
	for want, at := range cases {
		if got := handle(t, slog.LevelInfo, at, 0)["timestamp"]; got != want {
			t.Errorf("timestamp of %s = %v, want %s", at, got, want)
		}
	}
}

func TestEachLevelHasItsTextAndNumber(t *testing.T) {
	cases := []struct {
		level  slog.Level
		text   string
		number float64
	}{
		{slog.LevelDebug, "DEBUG", 5},
		{slog.LevelInfo, "INFO", 9},
		{slog.LevelWarn, "WARN", 13},
		{slog.LevelWarn + 2, "WARN", 13},
		{slog.LevelError, "ERROR", 17},
		{logging.LevelFatal, "FATAL", 21},
	}
	for _, c := range cases {
		got := handle(t, c.level, time.Now(), 0)
		if got["severity_text"] != c.text || got["severity_number"] != c.number {
			t.Errorf("level %d = %v %v, want %s %v", c.level, got["severity_text"], got["severity_number"], c.text, c.number)
		}
	}
}

func TestDebugIsOffByDefault(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Debug("detail")
	if buffer.Len() != 0 {
		t.Fatalf("a DEBUG line was written: %q", buffer.String())
	}
}

func TestTheLevelOfTheHandlerFollowsItsLeveler(t *testing.T) {
	var buffer bytes.Buffer
	level := new(slog.LevelVar)
	logger := slog.New(logging.NewHandler(&buffer, fixedResource(t), level).WithGroup("listener"))
	logger.Debug("detail")
	if buffer.Len() != 0 {
		t.Fatalf("a DEBUG line was written at INFO: %q", buffer.String())
	}
	level.Set(slog.LevelDebug)
	logger.Debug("detail")
	if got := decode(t, &buffer); got["severity_text"] != "DEBUG" {
		t.Fatalf("severity_text = %v, want DEBUG once the level is DEBUG", got["severity_text"])
	}
	buffer.Reset()
	level.Set(slog.LevelError)
	logger.Warn("warning")
	if buffer.Len() != 0 {
		t.Fatalf("a WARN line was written at ERROR: %q", buffer.String())
	}
}

// emitter logs from a method, so that its code location names a receiver.
type emitter struct {
	logger *slog.Logger
	line   int
}

func (e *emitter) warn() {
	_, _, e.line, _ = runtime.Caller(0)
	e.logger.Warn("something went wrong")
}

func (e *emitter) info() {
	e.logger.Info("something happened")
}

func TestAWarnLineCarriesItsCodeLocation(t *testing.T) {
	logger, buffer := newLogger(t)
	e := &emitter{logger: logger}
	e.warn()
	attributes := decode(t, buffer).attributes(t)
	want := map[string]any{
		"code.function.name": repositoryModule + "/internal/logging_test.(*emitter).warn",
		"code.file.path":     "internal/logging/handler_test.go",
		"code.line.number":   float64(e.line + 1),
	}
	if !reflect.DeepEqual(attributes, want) {
		t.Fatalf("attributes = %v, want %v", attributes, want)
	}
}

func TestAnInfoLineCarriesNoCodeLocation(t *testing.T) {
	logger, buffer := newLogger(t)
	(&emitter{logger: logger}).info()
	if _, ok := decode(t, buffer)["attributes"]; ok {
		t.Fatalf("an INFO line carries attributes: %q", buffer.String())
	}
}

// entry returns a program counter that the runtime reports as the first line of function.
func entry(function any) uintptr {
	return reflect.ValueOf(function).Pointer() + 1
}

func TestALibraryLocationIsInModuleForm(t *testing.T) {
	attributes := handle(t, slog.LevelError, time.Now(), entry(listener.New)).attributes(t)
	if got := attributes["code.function.name"]; got != "github.com/actions/scaleset/listener.New" {
		t.Errorf("code.function.name = %v", got)
	}
	path, _ := attributes["code.file.path"].(string)
	if !regexp.MustCompile(`^github\.com/actions/scaleset@v\d+\.\d+\.\d+[^/]*/listener/listener\.go$`).MatchString(path) {
		t.Errorf("code.file.path = %q, want the module form with its version", path)
	}
}

func TestAStandardLibraryLocationIsItsPackagePath(t *testing.T) {
	attributes := handle(t, slog.LevelError, time.Now(), entry(strings.ToUpper)).attributes(t)
	if got := attributes["code.file.path"]; got != "strings/strings.go" {
		t.Errorf("code.file.path = %v, want strings/strings.go", got)
	}
}

func TestAMainPackageLocationIsRelativeToTheRepositoryRoot(t *testing.T) {
	attributes := handle(t, slog.LevelError, time.Now(), testMainPC).attributes(t)
	if got := attributes["code.function.name"]; got != "main.main" {
		t.Fatalf("code.function.name = %v, want main.main", got)
	}
	if got := attributes["code.file.path"]; got != "internal/logging/_testmain.go" {
		t.Errorf("code.file.path = %v, want internal/logging/_testmain.go", got)
	}
}

func TestAWarnRecordWithoutAProgramCounterCarriesNoLocation(t *testing.T) {
	if got, ok := handle(t, slog.LevelWarn, time.Now(), 0)["attributes"]; ok {
		t.Fatalf("attributes = %v, want none", got)
	}
}

func TestAGroupBecomesADottedPrefix(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.With("event_name", "listener.message").WithGroup("listener").Info("message received",
		slog.Int("lastMessageID", 7),
		slog.Group("statistics", slog.Int("assigned", 2)))
	got := decode(t, buffer)
	if got["event_name"] != "listener.message" {
		t.Errorf("event_name = %v, want listener.message at the top level", got["event_name"])
	}
	want := map[string]any{"listener.lastMessageID": float64(7), "listener.statistics.assigned": float64(2)}
	if attributes := got.attributes(t); !reflect.DeepEqual(attributes, want) {
		t.Errorf("attributes = %v, want %v", attributes, want)
	}
}

func TestAnEventNameOfTheRecordMovesToTheTopLevel(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Info("runner exited", slog.String("event_name", "runner.exited"))
	got := decode(t, buffer)
	if got["event_name"] != "runner.exited" {
		t.Errorf("event_name = %v, want runner.exited", got["event_name"])
	}
	if _, ok := got["attributes"]; ok {
		t.Errorf("the event_name stays under attributes: %v", got["attributes"])
	}
}

func TestNestedGroupsJoinTheirNames(t *testing.T) {
	var buffer bytes.Buffer
	handler := logging.NewHandler(&buffer, fixedResource(t), nil).WithGroup("listener").WithGroup("").WithGroup("session")
	slog.New(handler).Info("session opened", slog.Int("id", 3))
	want := map[string]any{"listener.session.id": float64(3)}
	if attributes := decode(t, &buffer).attributes(t); !reflect.DeepEqual(attributes, want) {
		t.Errorf("attributes = %v, want %v", attributes, want)
	}
}

func TestAnEventNameInsideAGroupStaysAnAttribute(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.WithGroup("listener").Info("message received", slog.String("event_name", "inner"))
	got := decode(t, buffer)
	if _, ok := got["event_name"]; ok {
		t.Errorf("a grouped event_name moved to the top level: %v", got)
	}
	if got.attributes(t)["listener.event_name"] != "inner" {
		t.Errorf("attributes = %v, want listener.event_name", got["attributes"])
	}
}

// secretValue logs as a group of two values.
type secretValue struct{}

func (secretValue) LogValue() slog.Value {
	return slog.GroupValue(slog.String("name", "mac-mini-small-aaaaaaaa"), slog.String("config", "[redacted]"))
}

func TestALogValuerIsResolvedAndFlattened(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Info("runner started", slog.Any("request", secretValue{}))
	want := map[string]any{"request.name": "mac-mini-small-aaaaaaaa", "request.config": "[redacted]"}
	if attributes := decode(t, buffer).attributes(t); !reflect.DeepEqual(attributes, want) {
		t.Errorf("attributes = %v, want %v", attributes, want)
	}
}

func TestAnEmptyValueIsLeftOut(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.With(slog.String("runner.class", "")).Info("runner started",
		slog.String("runner.name", ""),
		slog.Any("error", nil),
		slog.Group("empty"),
		slog.String("event_name", ""),
		slog.Int("runner.count", 0))
	got := decode(t, buffer)
	if _, ok := got["event_name"]; ok {
		t.Errorf("an empty event_name is written: %v", got)
	}
	want := map[string]any{"runner.count": float64(0)}
	if attributes := got.attributes(t); !reflect.DeepEqual(attributes, want) {
		t.Errorf("attributes = %v, want %v", attributes, want)
	}
}

func TestAMultiLineValueStaysOnOneLine(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Info("repair step failed", slog.String("error.detail", "first\nsecond"))
	if got := decode(t, buffer).attributes(t)["error.detail"]; got != "first\nsecond" {
		t.Errorf("error.detail = %q", got)
	}
}

func TestAnErrorValueIsItsMessage(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Info("repair step done", slog.Any("error", context.Canceled))
	if got := decode(t, buffer).attributes(t)["error"]; got != context.Canceled.Error() {
		t.Errorf("error = %v, want %q", got, context.Canceled.Error())
	}
}
