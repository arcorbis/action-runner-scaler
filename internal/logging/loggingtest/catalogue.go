package loggingtest

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// Want is the levels and attributes of an event of the catalogue.
type Want struct {
	Levels []slog.Level
	// Attributes are present on every record of the event.
	Attributes map[string]slog.Kind
	// Optional are present on some records of the event.
	Optional map[string]slog.Kind
	// Prefix, when set, marks an event a library writes: any attribute under it is allowed, and the body is the library's.
	Prefix string
}

// withError returns the attributes and the attributes of an error: error.type, exception.type and exception.stacktrace.
func withError(attributes map[string]slog.Kind) map[string]slog.Kind {
	merged := map[string]slog.Kind{"error.type": slog.KindString, "exception.type": slog.KindString, "exception.stacktrace": slog.KindString}
	maps.Copy(merged, attributes)
	return merged
}

// jobAttributes returns the attributes of every job record and more: the class, the repository, the workflow, its run, and the job's name and ID.
func jobAttributes(more map[string]slog.Kind) map[string]slog.Kind {
	merged := map[string]slog.Kind{
		"runner.class": slog.KindString, "vcs.repository.name": slog.KindString, "cicd.pipeline.name": slog.KindString,
		"cicd.pipeline.run.id": slog.KindInt64, "cicd.pipeline.task.name": slog.KindString, "cicd.pipeline.task.run.id": slog.KindString,
	}
	maps.Copy(merged, more)
	return merged
}

// errorOptional holds the attribute that an error of a safe type adds.
var errorOptional = map[string]slog.Kind{"exception.message": slog.KindString}

// imageInputs returns the attributes of the inputs of an image, and more.
func imageInputs(more map[string]slog.Kind) map[string]slog.Kind {
	merged := map[string]slog.Kind{"image.xcode.version": slog.KindString, "image.xcode.build": slog.KindString, "image.runner.version": slog.KindString}
	maps.Copy(merged, more)
	return merged
}

// Catalogue is the event catalogue of arcorbis/homelab-infra#65.
var Catalogue = map[string]Want{
	"listener.message":  {Levels: []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.scale_set.id": slog.KindInt64}, Prefix: "listener."},
	"scaler.started":    {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.class.count": slog.KindInt64}},
	"scaler.stopped":    {Levels: []slog.Level{slog.LevelInfo}},
	"metrics.serving":   {Levels: []slog.Level{slog.LevelInfo}},
	"scaler.failed":     {Levels: []slog.Level{logging.LevelFatal}, Attributes: withError(nil), Optional: errorOptional},
	"scaler.panicked":   {Levels: []slog.Level{logging.LevelFatal}, Attributes: map[string]slog.Kind{"exception.type": slog.KindString, "exception.stacktrace": slog.KindString}},
	"scaleset.serving":  {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.scale_set.id": slog.KindInt64, "runner.scale_set.labels": slog.KindString, "runner.scale_set.max_runners": slog.KindInt64}},
	"scaleset.replaced": {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.scale_set.id": slog.KindInt64, "runner.scale_set.labels": slog.KindString, "runner.scale_set.replaced_labels": slog.KindString}},
	"job.assigned":      {Levels: []slog.Level{slog.LevelInfo}, Attributes: jobAttributes(nil)},
	"job.started":       {Levels: []slog.Level{slog.LevelInfo}, Attributes: jobAttributes(map[string]slog.Kind{"runner.id": slog.KindString}), Optional: map[string]slog.Kind{"job.queue.duration": slog.KindFloat64}},
	"job.completed": {
		Levels:     []slog.Level{slog.LevelInfo, slog.LevelWarn},
		Attributes: jobAttributes(map[string]slog.Kind{"cicd.pipeline.task.run.result": slog.KindString}),
		Optional:   map[string]slog.Kind{"runner.id": slog.KindString, "job.duration": slog.KindFloat64},
	},
	"session.close.failed":     {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.class": slog.KindString}), Optional: errorOptional},
	"runner.online":            {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.online.duration": slog.KindFloat64}},
	"runner.offline":           {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.offline.duration": slog.KindFloat64}},
	"runner.started":           {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}},
	"runner.adopted":           {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}},
	"runner.dead.removed":      {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}},
	"runner.dead.list.failed":  {Levels: []slog.Level{slog.LevelWarn}, Attributes: withError(map[string]slog.Kind{"runner.class": slog.KindString}), Optional: errorOptional},
	"runner.container.exited":  {Levels: []slog.Level{slog.LevelInfo, slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "process.exit.code": slog.KindInt64}, Optional: map[string]slog.Kind{"runner.exit.cause": slog.KindString}},
	"runner.vm.exited":         {Levels: []slog.Level{slog.LevelInfo, slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "process.exit.code": slog.KindInt64}, Optional: map[string]slog.Kind{"runner.exit.cause": slog.KindString}},
	"runner.vm.orphan.removed": {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString}},
	"runner.vm.remove.failed":  {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.id": slog.KindString}), Optional: errorOptional},
	"runner.exited":            {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.duration": slog.KindFloat64, "runner.busy": slog.KindBool}},
	"runner.stop.failed":       {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}), Optional: errorOptional},
	"runner.stopped": {
		Levels:     []slog.Level{slog.LevelInfo},
		Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.stop.reason": slog.KindString},
		Optional:   map[string]slog.Kind{"runner.idle.duration": slog.KindFloat64},
	},
	"runner.removed":               {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}},
	"runner.remove.failed":         {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString}), Optional: errorOptional},
	"runner.class.paused":          {Levels: []slog.Level{slog.LevelError}, Attributes: map[string]slog.Kind{"runner.id": slog.KindString, "runner.class": slog.KindString, "runner.early_exits": slog.KindInt64, "runner.pause.duration": slog.KindFloat64}},
	"repair.step.done":             {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.repair.step": slog.KindString}},
	"repair.step.failed":           {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.class": slog.KindString, "runner.repair.step": slog.KindString}), Optional: errorOptional},
	"host.recovered":               {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"host.recovery.duration": slog.KindFloat64}},
	"host.resumed":                 {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"host.sleep.duration": slog.KindFloat64}},
	"host.recovery.failed":         {Levels: []slog.Level{slog.LevelError}, Attributes: withError(nil), Optional: errorOptional},
	"machine.clock.skewed":         {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.machine.clock.skew": slog.KindFloat64}},
	"machine.restarted":            {Levels: []slog.Level{slog.LevelInfo}},
	"machine.lost":                 {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString, "runner.busy.count": slog.KindInt64}},
	"machine.leftover.stopped":     {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString, "process.pid": slog.KindInt64}},
	"machine.leftover.stop.failed": {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.machine.name": slog.KindString}), Optional: errorOptional},
	"machine.started":              {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString}},
	"machine.kept":                 {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString}},
	"machine.stopped":              {Levels: []slog.Level{slog.LevelInfo}, Attributes: map[string]slog.Kind{"runner.machine.name": slog.KindString}},
	"machine.list.failed":          {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.machine.name": slog.KindString}), Optional: errorOptional},
	"capacity.decided": {
		Levels: []slog.Level{slog.LevelDebug},
		Attributes: map[string]slog.Kind{
			"runner.class": slog.KindString, "runner.capacity.granted": slog.KindBool, "runner.capacity.reason": slog.KindString,
			"runner.capacity.cpus.free": slog.KindInt64, "runner.capacity.memory.free": slog.KindInt64,
		},
	},
	"image.check": {
		Levels:   []slog.Level{slog.LevelInfo, slog.LevelWarn},
		Optional: imageInputs(withError(map[string]slog.Kind{"image.changed": slog.KindBool, "exception.message": slog.KindString})),
	},
	"image.build.started":   {Levels: []slog.Level{slog.LevelInfo}, Attributes: imageInputs(nil)},
	"image.build.succeeded": {Levels: []slog.Level{slog.LevelInfo}, Attributes: imageInputs(map[string]slog.Kind{"image.build.duration": slog.KindFloat64})},
	"image.build.failed":    {Levels: []slog.Level{slog.LevelError}, Attributes: imageInputs(withError(nil)), Optional: errorOptional},
	"image.build.skipped":   {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"image.build.skip.reason": slog.KindString}},
	"image.swapped":         {Levels: []slog.Level{slog.LevelInfo}, Attributes: imageInputs(nil)},
	"capacity.reserved":     {Levels: []slog.Level{slog.LevelWarn}, Attributes: map[string]slog.Kind{"runner.class": slog.KindString, "runner.capacity.wait.duration": slog.KindFloat64}},
	"key.file.read.failed":  {Levels: []slog.Level{slog.LevelWarn}, Attributes: withError(nil), Optional: errorOptional},
	"machine.stop.failed":   {Levels: []slog.Level{slog.LevelError}, Attributes: withError(map[string]slog.Kind{"runner.machine.name": slog.KindString}), Optional: errorOptional},
}

// Check reports on t each way the record departs from its event in the catalogue: an unknown event, a level
// not listed, an attribute missing, extra or of another kind, a body of the scaler that holds a digit or one of the
// record's own string values, and any of hidden in the body, in a string value or in the resource.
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
		case !required && !isOptional && (want.Prefix == "" || !strings.HasPrefix(key, want.Prefix)):
			t.Errorf("%s: attribute %s is not in the catalogue", k.Event, key)
		}
		if want.Prefix == "" && value.Kind() == slog.KindString && value.String() != "" && strings.Contains(k.Body, value.String()) {
			t.Errorf("%s: the body %q holds the value of %s", k.Event, k.Body, key)
		}
		for _, text := range hidden {
			if strings.Contains(value.String(), text) {
				t.Errorf("%s: attribute %s holds %q", k.Event, key, text)
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(k.Resource)) {
		for _, text := range hidden {
			if strings.Contains(k.Resource[key].String(), text) {
				t.Errorf("%s: resource %s holds %q", k.Event, key, text)
			}
		}
	}
	if want.Prefix == "" && strings.ContainsFunc(k.Body, unicode.IsDigit) {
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
