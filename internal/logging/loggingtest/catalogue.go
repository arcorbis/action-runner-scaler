package loggingtest

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// Want is the levels and attributes of an event of the catalogue.
type Want struct {
	Levels []slog.Level
	// Attributes are present on every record of the event.
	Attributes map[string]slog.Kind
	// Optional are present on some records of the event.
	Optional map[string]slog.Kind
}

// errorKind is the kind of the error attribute of a failure, until the error attributes of the catalogue replace it.
const errorKind = slog.KindAny

// Catalogue is the event catalogue of arcorbis/homelab-infra#65, for the events the scaler writes itself.
var Catalogue = map[string]Want{
	"scaler.started":          {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.class.count": slog.KindInt64}},
	"scaler.stopped":          {Levels: []slog.Level{slog.LevelInfo}},
	"scaleset.serving":        {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.scale_set.id": slog.KindInt64, "runner.scale_set.max_runners": slog.KindInt64}},
	"session.close.failed":    {Levels: []slog.Level{slog.LevelError}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "error": errorKind}},
	"runner.started":          {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}},
	"runner.adopted":          {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}},
	"runner.container.exited": {Levels: []slog.Level{slog.LevelInfo, slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "process.exit.code": slog.KindInt64}},
	"runner.exited":           {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.duration": slog.KindFloat64, "runner.busy": slog.KindBool}},
	"runner.stopped": {
		Levels:     []slog.Level{slog.LevelInfo},
		Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.stop.reason": slog.KindString},
		Optional:   map[string]slog.Kind{"runner.idle.duration": slog.KindFloat64},
	},
	"runner.class.paused": {Levels: []slog.Level{slog.LevelError}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.early_exits": slog.KindInt64, "runner.pause.duration": slog.KindFloat64}},
	"repair.step.done":    {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.repair.step": slog.KindString}},
	"repair.step.failed":  {Levels: []slog.Level{slog.LevelError}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.repair.step": slog.KindString, "error": errorKind}},
	"machine.started":     {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString}},
	"machine.kept":        {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString}},
	"machine.stopped":     {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString}},
	"machine.list.failed": {Levels: []slog.Level{slog.LevelError}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString, "error": errorKind}},
	"machine.stop.failed": {Levels: []slog.Level{slog.LevelError}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString, "error": errorKind}},
}

// Check reports on t each way the record departs from its event in the catalogue: an unknown event, a level
// not listed, an attribute missing, extra or of another kind, a body that holds a digit or one of the record's
// own string values, and any of hidden in the body or in a string value.
func (k Record) Check(t testing.TB, hidden ...string) {
	t.Helper()
	want, ok := Catalogue[k.Event]
	if !ok {
		t.Errorf("event %q of %q is not in the catalogue", k.Event, k.Body)
		return
	}
	if !slices.Contains(want.Levels, k.Level) {
		t.Errorf("%s: level %s, want one of %v", k.Event, k.Level, want.Levels)
	}
	for key, kind := range want.Attributes {
		if value, ok := k.Attributes[key]; !ok {
			t.Errorf("%s: attribute %s is missing", k.Event, key)
		} else if value.Kind() != kind {
			t.Errorf("%s: attribute %s is a %s, want a %s", k.Event, key, value.Kind(), kind)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(k.Attributes)) {
		value := k.Attributes[key]
		_, required := want.Attributes[key]
		optional, isOptional := want.Optional[key]
		switch {
		case isOptional && value.Kind() != optional:
			t.Errorf("%s: attribute %s is a %s, want a %s", k.Event, key, value.Kind(), optional)
		case !required && !isOptional:
			t.Errorf("%s: attribute %s is not in the catalogue", k.Event, key)
		}
		if value.Kind() == slog.KindString && value.String() != "" && strings.Contains(k.Body, value.String()) {
			t.Errorf("%s: the body %q holds the value of %s", k.Event, k.Body, key)
		}
		for _, text := range hidden {
			if strings.Contains(value.String(), text) {
				t.Errorf("%s: attribute %s holds %q", k.Event, key, text)
			}
		}
	}
	if strings.ContainsFunc(k.Body, unicode.IsDigit) {
		t.Errorf("%s: the body %q holds a number", k.Event, k.Body)
	}
	for _, text := range hidden {
		if strings.Contains(k.Body, text) {
			t.Errorf("%s: the body %q holds %q", k.Event, k.Body, text)
		}
	}
}

// CheckAll checks every record of the recorder, and fails when it holds none.
func (r *Recorder) CheckAll(t testing.TB, hidden ...string) {
	t.Helper()
	records := r.Records()
	if len(records) == 0 {
		t.Error("no record: the check proves nothing")
	}
	for _, record := range records {
		record.Check(t, hidden...)
	}
}
