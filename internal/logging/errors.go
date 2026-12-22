package logging

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// traceLimit is the largest exception.stacktrace kept whole, in bytes.
const traceLimit = 256 << 10

// omissionReserve is the room kept for the omission line when a trace is cut.
const omissionReserve = 64

// SafeError is an error whose own message holds fixed words and catalogue attributes only.
// Its message is written in exception.message and on its line of the trace. The message of any other type is left out,
// except a fixed description of a well-known error.
type SafeError interface {
	error
	// SafeMessage returns the message of the error itself, without the message of its cause.
	SafeMessage() string
}

// Error returns the attributes of a failure, inlined: error.type and exception.type, the type of the root cause;
// exception.message, the safe parts of the chain, outermost first, when there is one; and exception.stacktrace,
// one line per type of the Unwrap chain, outermost first, each with its safe part, each member of a join with its
// own indented chain.
func Error(err error) slog.Attr {
	if err == nil {
		return slog.Attr{}
	}
	kind := ErrorType(err)
	attributes := []slog.Attr{slog.String(AttributeErrorType, kind), slog.String(AttributeExceptionType, kind)}
	if message := strings.Join(appendMessage(nil, err), ": "); message != "" {
		attributes = append(attributes, slog.String(AttributeExceptionMessage, message))
	}
	trace := strings.Join(appendChain(nil, err, "", ""), "\n")
	attributes = append(attributes, slog.String(AttributeExceptionStacktrace, cut(trace)))
	return slog.Attr{Value: slog.GroupValue(attributes...)}
}

// Message returns the safe parts of the chain of err, outermost first, joined by ": ": the value of
// exception.message. It is empty when the chain has no safe part.
func Message(err error) string {
	if err == nil {
		return ""
	}
	return strings.Join(appendMessage(nil, err), ": ")
}

// ErrorType returns the Go type of the root cause of err, the value of error.type.
// The root cause is the innermost error of the Unwrap chain; a join leads to its first member.
func ErrorType(err error) string {
	for {
		var next error
		switch wrapper := err.(type) {
		case interface{ Unwrap() []error }:
			if members := wrapper.Unwrap(); len(members) != 0 {
				next = members[0]
			}
		case interface{ Unwrap() error }:
			next = wrapper.Unwrap()
		}
		if next == nil {
			return fmt.Sprintf("%T", err)
		}
		err = next
	}
}

// appendMessage appends the safe parts of the chain of err, outermost first. The members of a join make one part,
// their own messages joined by "; ".
func appendMessage(parts []string, err error) []string {
	for err != nil {
		if part := ownMessage(err); part != "" {
			parts = append(parts, part)
		}
		switch wrapper := err.(type) {
		case *CommandError:
			parts = appendMessage(parts, wrapper.Err)
			if suffix := wrapper.suffix(); suffix != "" {
				parts = append(parts, suffix)
			}
			return parts
		case interface{ Unwrap() []error }:
			var members []string
			for _, member := range wrapper.Unwrap() {
				if message := strings.Join(appendMessage(nil, member), ": "); message != "" {
					members = append(members, message)
				}
			}
			if len(members) != 0 {
				parts = append(parts, strings.Join(members, "; "))
			}
			return parts
		case interface{ Unwrap() error }:
			err = wrapper.Unwrap()
		default:
			return parts
		}
	}
	return parts
}

// ownMessage returns the safe message of err itself, without its cause: the message of a SafeError, or a fixed
// description of a well-known error. A name, an address, a URL or a path of the error is never part of it.
func ownMessage(err error) string {
	switch err {
	case context.Canceled:
		return "context canceled"
	case context.DeadlineExceeded:
		return "context deadline exceeded"
	case exec.ErrNotFound:
		return "executable not found"
	case io.EOF:
		return "EOF"
	case io.ErrUnexpectedEOF:
		return "unexpected EOF"
	case fs.ErrNotExist:
		return "file does not exist"
	case fs.ErrPermission:
		return "permission denied"
	}
	switch known := err.(type) {
	case SafeError:
		return known.SafeMessage()
	case *exec.ExitError:
		if known.ProcessState != nil {
			return known.ProcessState.String()
		}
	case syscall.Errno:
		return known.Error()
	case *fs.PathError:
		return known.Op
	case *os.SyscallError:
		return known.Syscall
	case *net.OpError:
		return known.Op
	case *url.Error:
		return known.Op
	}
	return ""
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

// describe returns the dynamic type of err, and its own safe message when it has one.
func describe(err error) string {
	kind := fmt.Sprintf("%T", err)
	message := ownMessage(err)
	if command, ok := err.(*CommandError); ok && command.suffix() != "" {
		message += ": " + command.suffix()
	}
	if message == "" {
		return kind
	}
	return kind + ": " + message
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
