package loggingtest

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
)

// eventKey is the attribute that names the event of a record.
const eventKey = "event_name"

// Record is one record, with its attributes flattened under dotted keys.
type Record struct {
	Level slog.Level
	Body  string
	// Event is the value of the top-level event_name attribute, or empty.
	Event      string
	Attributes map[string]slog.Value
	// Resource holds the resource of a parsed line; a recorded record has none.
	Resource map[string]slog.Value
}

// Recorder is a slog.Handler that keeps every record of its logger and of the loggers derived from it.
type Recorder struct {
	store  *store
	attrs  []slog.Attr
	prefix string
}

type store struct {
	mu      sync.Mutex
	records []Record
}

// New returns an empty recorder.
func New() *Recorder {
	return &Recorder{store: &store{}}
}

// Logger returns a logger that writes to the recorder.
func (r *Recorder) Logger() *slog.Logger {
	return slog.New(r)
}

// Enabled reports true for every level: a test sees every record.
func (r *Recorder) Enabled(context.Context, slog.Level) bool {
	return true
}

// Handle keeps the record.
func (r *Recorder) Handle(_ context.Context, record slog.Record) error {
	kept := Record{Level: record.Level, Body: record.Message, Attributes: map[string]slog.Value{}}
	for _, attr := range r.attrs {
		kept.add(attr, "")
	}
	record.Attrs(func(attr slog.Attr) bool {
		kept.add(attr, r.prefix)
		return true
	})
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.store.records = append(r.store.records, kept)
	return nil
}

// WithAttrs returns a recorder sharing the store that adds the attributes to each record.
func (r *Recorder) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := *r
	clone.attrs = slices.Clone(r.attrs)
	for _, attr := range attrs {
		clone.attrs = append(clone.attrs, slog.Attr{Key: r.prefix + attr.Key, Value: attr.Value})
	}
	return &clone
}

// WithGroup returns a recorder sharing the store that puts the attributes of each record under the group.
func (r *Recorder) WithGroup(name string) slog.Handler {
	if name == "" {
		return r
	}
	clone := *r
	clone.prefix = r.prefix + name + "."
	return &clone
}

func (k *Record) add(attr slog.Attr, prefix string) {
	value := attr.Value.Resolve()
	key := prefix + attr.Key
	if value.Kind() == slog.KindGroup {
		inner := prefix
		if attr.Key != "" {
			inner = key + "."
		}
		for _, member := range value.Group() {
			k.add(member, inner)
		}
		return
	}
	if key == eventKey {
		k.Event = value.String()
		return
	}
	k.Attributes[key] = value
}

// Records returns every record kept, in order.
func (r *Recorder) Records() []Record {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	return slices.Clone(r.store.records)
}

// Events returns the records of the event, in order.
func (r *Recorder) Events(event string) []Record {
	var found []Record
	for _, record := range r.Records() {
		if record.Event == event {
			found = append(found, record)
		}
	}
	return found
}

// String renders every record, one per line, for a test that looks for a string anywhere.
func (r *Recorder) String() string {
	var text strings.Builder
	for _, record := range r.Records() {
		fmt.Fprintf(&text, "%s %s %q", record.Level, record.Event, record.Body)
		for _, key := range slices.Sorted(maps.Keys(record.Attributes)) {
			fmt.Fprintf(&text, " %s=%v", key, record.Attributes[key])
		}
		text.WriteString("\n")
	}
	return text.String()
}
