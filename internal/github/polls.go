package github

import (
	"context"
	"log/slog"
)

// pollMessage is the body of the record the listener writes before each poll.
const pollMessage = "Getting next message"

// QuietPolls returns a logger for a listener that writes the record of each poll at DEBUG and every other record
// at its own level.
func QuietPolls(logger *slog.Logger) *slog.Logger {
	return slog.New(pollHandler{inner: logger.Handler()})
}

// pollHandler lowers the record of each poll to DEBUG.
type pollHandler struct {
	inner slog.Handler
}

func (h pollHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h pollHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == pollMessage {
		record.Level = slog.LevelDebug
		if !h.inner.Enabled(ctx, record.Level) {
			return nil
		}
	}
	return h.inner.Handle(ctx, record)
}

func (h pollHandler) WithAttrs(attributes []slog.Attr) slog.Handler {
	return pollHandler{inner: h.inner.WithAttrs(attributes)}
}

func (h pollHandler) WithGroup(name string) slog.Handler {
	return pollHandler{inner: h.inner.WithGroup(name)}
}
