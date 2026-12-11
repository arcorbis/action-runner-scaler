package logging

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"runtime/debug"
)

// panicExitCode is the exit code of the process after a panic.
const panicExitCode = 2

// argumentWords matches the argument words at the end of a function line of a stack, such as (0xc000012345, 0x2).
var argumentWords = regexp.MustCompile(`(?m)^([^\t].*)\([^()]*\)$`)

// Recover, deferred at the top of a goroutine, writes scaler.panicked at FATAL with the type of the panic value and
// the stack of the goroutine, its function lines without argument words, then exits the process with code 2.
// The panic value itself is not written: it may hold data. The runtime prints at most 100 frames of a stack,
// far below the limit of a trace, so the stack is never cut.
func Recover(logger *slog.Logger) {
	value := recover()
	if value == nil {
		return
	}
	stack := argumentWords.ReplaceAllString(string(debug.Stack()), "$1()")
	logger.Log(context.Background(), LevelFatal, "scaler panicked", Event(EventScalerPanicked),
		slog.String(AttributeExceptionType, fmt.Sprintf("%T", value)),
		slog.String(AttributeExceptionStacktrace, stack))
	os.Exit(panicExitCode)
}
