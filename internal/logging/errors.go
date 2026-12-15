package logging

import (
	"fmt"
	"log/slog"
	"strings"
)

// traceLimit is the largest exception.stacktrace kept whole, in bytes.
const traceLimit = 256 << 10

// omissionReserve is the room kept for the omission line when a trace is cut.
const omissionReserve = 64

// SafeError is an error whose own message holds fixed words and catalogue attributes only.
// Its message is written in exception.message and on its line of the trace. The message of any other type is left out.
type SafeError interface {
	error
	// SafeMessage returns the message of the error itself, without the message of its cause.
	SafeMessage() string
}

// Error returns the attributes of a failure, inlined: error.type and exception.type, the dynamic type of err;
// exception.message when that type is a SafeError; and exception.stacktrace, one line per type of the Unwrap chain,
// outermost first, each member of a join with its own indented chain.
func Error(err error) slog.Attr {
	if err == nil {
		return slog.Attr{}
	}
	kind := ErrorType(err)
	attributes := []slog.Attr{slog.String(AttributeErrorType, kind), slog.String(AttributeExceptionType, kind)}
	if safe, ok := err.(SafeError); ok {
		attributes = append(attributes, slog.String(AttributeExceptionMessage, safe.SafeMessage()))
	}
	trace := strings.Join(appendChain(nil, err, "", ""), "\n")
	attributes = append(attributes, slog.String(AttributeExceptionStacktrace, cut(trace)))
	return slog.Attr{Value: slog.GroupValue(attributes...)}
}

// ErrorType returns the dynamic Go type of err, the value of error.type.
func ErrorType(err error) string {
	return fmt.Sprintf("%T", err)
}

// appendChain appends the lines of the chain of err: the first with first in front, the others with rest.
func appendChain(lines []string, err error, first, rest string) []string {
	prefix := first
	for err != nil {
		lines = append(lines, prefix+describe(err))
		prefix = rest
		var members []error
		switch wrapper := err.(type) {
		case interface{ Unwrap() []error }:
			members = wrapper.Unwrap()
		case interface{ Unwrap() error }:
			err = wrapper.Unwrap()
			continue
		}
		for _, member := range members {
			lines = appendChain(lines, member, rest+"  - ", rest+"    ")
		}
		return lines
	}
	return lines
}

// describe returns the type of err, and its own message when the type is a SafeError.
func describe(err error) string {
	kind := ErrorType(err)
	if safe, ok := err.(SafeError); ok {
		return kind + ": " + safe.SafeMessage()
	}
	return kind
}

// cut keeps a trace above traceLimit to its first and last lines within the limit, the lines between replaced by one omission line.
func cut(trace string) string {
	if len(trace) <= traceLimit {
		return trace
	}
	lines := strings.Split(trace, "\n")
	half := (traceLimit - omissionReserve) / 2
	head, size := 0, 0
	for head < len(lines) && size+len(lines[head])+1 <= half {
		size += len(lines[head]) + 1
		head++
	}
	tail, size := len(lines), 0
	for tail > head && size+len(lines[tail-1])+1 <= half {
		size += len(lines[tail-1]) + 1
		tail--
	}
	kept := append(lines[:head:head], fmt.Sprintf("[… %d frames omitted …]", tail-head))
	return strings.Join(append(kept, lines[tail:]...), "\n")
}
