package loggingtest

import (
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

const (
	timestampField      = "timestamp"
	severityTextField   = "severity_text"
	severityNumberField = "severity_number"
	bodyField           = "body"
	resourceField       = "resource"
	attributesField     = "attributes"
)

// lineFields are the fields of a line of the data model. A line without attributes has no attributes field.
var lineFields = []string{timestampField, severityTextField, severityNumberField, bodyField, eventKey, resourceField, attributesField}

// severity is the level and the severity number of a severity text.
type severity struct {
	level  slog.Level
	number int64
}

var severities = map[string]severity{
	"DEBUG": {slog.LevelDebug, 5},
	"INFO":  {slog.LevelInfo, 9},
	"WARN":  {slog.LevelWarn, 13},
	"ERROR": {slog.LevelError, 17},
	"FATAL": {logging.LevelFatal, 21},
}

// location holds the attributes of the code location that a line of level WARN and above carries.
var location = map[string]slog.Kind{"code.function.name": slog.KindString, "code.file.path": slog.KindString, "code.line.number": slog.KindInt64}

// ParseLines decodes each line of a log in the data model into a record. It reports on t each line that is not a
// JSON object, lacks a field of the model or holds another, or departs from the code location its level requires.
// The code location is checked and left out of the record's attributes.
func ParseLines(t testing.TB, log string) []Record {
	t.Helper()
	var records []Record
	for text := range strings.Lines(log) {
		if record, ok := parseLine(t, text); ok {
			records = append(records, record)
		}
	}
	return records
}

// CheckLines parses every line of the log and checks it against the catalogue. It fails when the log holds no line.
func CheckLines(t testing.TB, log string, hidden ...string) []Record {
	t.Helper()
	records := ParseLines(t, log)
	if len(records) == 0 {
		t.Error("no line: the check proves nothing")
	}
	for _, record := range records {
		record.Check(t, hidden...)
	}
	return records
}

func parseLine(t testing.TB, text string) (Record, bool) {
	t.Helper()
	text = strings.TrimSpace(text)
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var line map[string]any
	if err := decoder.Decode(&line); err != nil {
		t.Errorf("line %q is not a JSON object: %v", text, err)
		return Record{}, false
	}
	for _, field := range slices.Sorted(maps.Keys(line)) {
		if !slices.Contains(lineFields, field) {
			t.Errorf("line %q holds the field %s, outside the data model", text, field)
		}
	}
	timestamp, _ := line[timestampField].(string)
	if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil || !strings.HasSuffix(timestamp, "Z") {
		t.Errorf("line %q: timestamp %q is not RFC 3339 in UTC", text, timestamp)
	}
	severityText, _ := line[severityTextField].(string)
	known, ok := severities[severityText]
	if !ok {
		t.Errorf("line %q: severity_text %q is not a severity the scaler writes", text, severityText)
		return Record{}, false
	}
	if number, _ := line[severityNumberField].(json.Number); number.String() != strconv.FormatInt(known.number, 10) {
		t.Errorf("line %q: severity_number %v, want %d", text, line[severityNumberField], known.number)
	}
	body, isString := line[bodyField].(string)
	if !isString {
		t.Errorf("line %q has no body", text)
	}
	event, _ := line[eventKey].(string)
	if event == "" {
		t.Errorf("line %q has no event_name", text)
	}
	resource, _ := line[resourceField].(map[string]any)
	if len(resource) == 0 {
		t.Errorf("line %q has no resource", text)
	}
	attributes, isObject := line[attributesField].(map[string]any)
	if _, present := line[attributesField]; present && (!isObject || len(attributes) == 0) {
		t.Errorf("line %q: attributes is not an object with members", text)
	}
	record := Record{Level: known.level, Body: body, Event: event, Attributes: map[string]slog.Value{}, Resource: map[string]slog.Value{}}
	kinds := maps.Clone(location)
	if want, ok := Catalogue[event]; ok {
		maps.Copy(kinds, want.Optional)
		maps.Copy(kinds, want.Attributes)
	}
	for key, raw := range attributes {
		record.Attributes[key] = valueOf(raw, kinds[key])
	}
	for key, raw := range resource {
		record.Resource[key] = valueOf(raw, slog.KindAny)
	}
	record.checkLocation(t, text)
	return record, true
}

// checkLocation reports a code location missing from a line of level WARN and above or present below it, then drops it.
func (k Record) checkLocation(t testing.TB, text string) {
	t.Helper()
	for _, key := range slices.Sorted(maps.Keys(location)) {
		value, present := k.Attributes[key]
		switch {
		case k.Level < slog.LevelWarn && present:
			t.Errorf("line %q below WARN carries %s", text, key)
		case k.Level >= slog.LevelWarn && !present:
			t.Errorf("line %q of level %s lacks %s", text, k.Level, key)
		case present && value.Kind() != location[key]:
			t.Errorf("line %q: %s is a %s, want a %s", text, key, value.Kind(), location[key])
		case present && value.Kind() == slog.KindString && value.String() == "":
			t.Errorf("line %q: %s is empty", text, key)
		}
		delete(k.Attributes, key)
	}
}

// valueOf converts a decoded JSON value to a slog value. A number becomes a float when want is a float or the number
// has a fraction, and an integer otherwise.
func valueOf(raw any, want slog.Kind) slog.Value {
	switch v := raw.(type) {
	case string:
		return slog.StringValue(v)
	case bool:
		return slog.BoolValue(v)
	case json.Number:
		if integer, err := v.Int64(); err == nil && want != slog.KindFloat64 {
			return slog.Int64Value(integer)
		}
		if float, err := v.Float64(); err == nil {
			return slog.Float64Value(float)
		}
	}
	return slog.AnyValue(raw)
}
