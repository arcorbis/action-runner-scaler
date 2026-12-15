package logging

import (
	"context"
	"io"
	"log/slog"
	"slices"
)

const (
	timestampKey      = "timestamp"
	severityTextKey   = "severity_text"
	severityNumberKey = "severity_number"
	bodyKey           = "body"
	eventNameKey      = "event_name"
	resourceKey       = "resource"
	attributesKey     = "attributes"
	// timestampLayout is RFC 3339 in UTC with nine fractional digits.
	timestampLayout = "2006-01-02T15:04:05.000000000Z"
)

// handler writes records in the data model through a JSON handler. Its attributes and groups are kept flat, with dotted keys.
type handler struct {
	inner    slog.Handler
	resource slog.Attr
	locator  *locator
	// event is the event_name given with WithAttrs outside any group.
	event string
	// attributes holds the attributes given with WithAttrs, with their dotted keys.
	attributes []slog.Attr
	// prefix is the dotted path of the open groups, empty or ending with a dot.
	prefix string
}

// NewHandler returns a handler that writes one JSON line per record of the level of leveler and above to w,
// INFO and above when leveler is nil.
// An event_name attribute given outside any group becomes the line's event_name; every other attribute goes
// under attributes, a group as a dotted prefix, and an attribute with an empty value is left out.
// A record of level WARN and above carries its code location.
func NewHandler(w io.Writer, resource Resource, leveler slog.Leveler) slog.Handler {
	return &handler{
		inner:    slog.NewJSONHandler(w, &slog.HandlerOptions{Level: leveler, ReplaceAttr: renameBuiltIn}),
		resource: resource.attr(),
		locator:  newLocator(),
	}
}

// renameBuiltIn gives the time, the level and the message of a record their names in the data model.
func renameBuiltIn(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.TimeKey:
		return slog.String(timestampKey, a.Value.Time().UTC().Format(timestampLayout))
	case slog.LevelKey:
		level, _ := a.Value.Any().(slog.Level)
		text, _ := severity(level)
		return slog.String(severityTextKey, text)
	case slog.MessageKey:
		return slog.Attr{Key: bodyKey, Value: a.Value}
	}
	return a
}

func (h *handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *handler) Handle(ctx context.Context, record slog.Record) error {
	event := h.event
	attributes := slices.Clone(h.attributes)
	record.Attrs(func(a slog.Attr) bool {
		if h.prefix == "" && a.Key == eventNameKey {
			event = a.Value.Resolve().String()
			return true
		}
		attributes = appendFlat(attributes, h.prefix, a)
		return true
	})
	if record.Level >= slog.LevelWarn {
		attributes = append(attributes, h.locator.attributes(record.PC)...)
	}
	_, number := severity(record.Level)
	out := slog.NewRecord(record.Time, record.Level, record.Message, 0)
	out.AddAttrs(slog.Int(severityNumberKey, number))
	if event != "" {
		out.AddAttrs(slog.String(eventNameKey, event))
	}
	out.AddAttrs(h.resource, slog.Attr{Key: attributesKey, Value: slog.GroupValue(attributes...)})
	return h.inner.Handle(ctx, out)
}

func (h *handler) WithAttrs(attributes []slog.Attr) slog.Handler {
	clone := *h
	clone.attributes = slices.Clip(h.attributes)
	for _, a := range attributes {
		if h.prefix == "" && a.Key == eventNameKey {
			clone.event = a.Value.Resolve().String()
			continue
		}
		clone.attributes = appendFlat(clone.attributes, h.prefix, a)
	}
	return &clone
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := *h
	clone.prefix = h.prefix + name + "."
	return &clone
}

// appendFlat appends the attribute under prefix, a group as one attribute per member with a dotted key.
// An attribute with an empty key or an empty value is left out.
func appendFlat(attributes []slog.Attr, prefix string, a slog.Attr) []slog.Attr {
	value := a.Value.Resolve()
	switch value.Kind() {
	case slog.KindGroup:
		inner := prefix
		if a.Key != "" {
			inner = prefix + a.Key + "."
		}
		for _, member := range value.Group() {
			attributes = appendFlat(attributes, inner, member)
		}
		return attributes
	case slog.KindString:
		if value.String() == "" {
			return attributes
		}
	case slog.KindAny:
		if value.Any() == nil {
			return attributes
		}
	}
	if a.Key == "" {
		return attributes
	}
	return append(attributes, slog.Attr{Key: prefix + a.Key, Value: value})
}
