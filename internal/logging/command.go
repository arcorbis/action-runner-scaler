package logging

import (
	"slices"
	"strings"
)

// verbWords bounds the subcommand words that name a command.
const verbWords = 2

// CommandError is the failure of an external program. Its safe message names the program and its subcommand words.
// The classified cause of its error output follows the message of the error it wraps.
type CommandError struct {
	// Program is the fixed name of the program, such as podman or tart.
	Program string
	// Verb is the fixed subcommand words, such as "machine start"; never a name, a path or another argument.
	Verb string
	// Cause is the classified cause of the error output.
	Cause ExitCause
	// Detail is the start of the error output. It is part of Error only and is never logged.
	Detail string
	// Err is the error of the process.
	Err error
}

// Error returns the text of the process error, then the start of the error output when there is one.
func (e *CommandError) Error() string {
	if e.Detail == "" {
		return e.Err.Error()
	}
	return e.Err.Error() + ": " + e.Detail
}

// Unwrap returns the error of the process.
func (e *CommandError) Unwrap() error {
	return e.Err
}

// SafeMessage returns the program and its subcommand words.
func (e *CommandError) SafeMessage() string {
	return strings.TrimSpace(e.Program + " " + e.Verb)
}

// suffix returns the classified cause when it is known, written after the message of the wrapped error.
func (e *CommandError) suffix() string {
	if e.Cause == ExitUnknown {
		return ""
	}
	return string(e.Cause)
}

// CommandVerb returns the leading arguments that are words, at most two, joined by a space.
// It stops at the first argument that is not one of words.
func CommandVerb(arguments, words []string) string {
	var verb []string
	for _, argument := range arguments {
		if len(verb) == verbWords || !slices.Contains(words, argument) {
			break
		}
		verb = append(verb, argument)
	}
	return strings.Join(verb, " ")
}
