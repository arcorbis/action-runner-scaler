package logging

import "log/slog"

// LevelFatal is the level of a record written right before the process stops.
const LevelFatal = slog.Level(12)

// severity returns the OpenTelemetry severity text and number of a level, rounded down to the nearest named level.
func severity(level slog.Level) (text string, number int) {
	switch {
	case level >= LevelFatal:
		return "FATAL", 21
	case level >= slog.LevelError:
		return "ERROR", 17
	case level >= slog.LevelWarn:
		return "WARN", 13
	case level >= slog.LevelInfo:
		return "INFO", 9
	}
	return "DEBUG", 5
}
