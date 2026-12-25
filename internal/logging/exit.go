package logging

import (
	"log/slog"
	"strings"
)

// ExitCause is the fixed set of diagnostic causes reported for runner failures.
type ExitCause string

const (
	ExitConnectionRefused   ExitCause = "connection_refused"
	ExitClockSkew           ExitCause = "clock_skew"
	ExitNetwork             ExitCause = "network"
	ExitRegistrationExpired ExitCause = "registration_expired"
	ExitMachineStopped      ExitCause = "machine_stopped"
	// ExitContainerNotKnown is a container that Podman lists but whose storage it cannot find.
	ExitContainerNotKnown ExitCause = "container_not_known"
	// ExitUserNamespace is a rootless Podman that cannot create its user namespace.
	ExitUserNamespace ExitCause = "user_namespace"
	ExitUnknown       ExitCause = "unknown"
)

// ExitOutput keeps only the tail of a runner process's combined output.
// The tail is cleared when the cause is read. Only the cause goes to the log.
type ExitOutput struct {
	tail [4096]byte
	size int
}

func (o *ExitOutput) Write(data []byte) (int, error) {
	capacity := len(o.tail)
	if len(data) >= capacity {
		o.size = copy(o.tail[:], data[len(data)-capacity:])
		return len(data), nil
	}
	if drop := o.size + len(data) - capacity; drop > 0 {
		o.size = copy(o.tail[:], o.tail[drop:o.size])
	}
	o.size += copy(o.tail[o.size:], data)
	return len(data), nil
}

// Cause classifies the diagnostic output and clears the buffer.
func (o *ExitOutput) Cause() ExitCause {
	text := strings.ToLower(string(o.tail[:o.size]))
	clear(o.tail[:])
	o.size = 0
	switch {
	case strings.Contains(text, "clock skew"), strings.Contains(text, "not yet valid"),
		strings.Contains(text, "not yet active"), strings.Contains(text, "certificate is not valid yet"):
		return ExitClockSkew
	case strings.Contains(text, "registration token has expired"), strings.Contains(text, "registration token expired"),
		strings.Contains(text, "jit configuration expired"):
		return ExitRegistrationExpired
	case strings.Contains(text, "container not known"):
		return ExitContainerNotKnown
	case strings.Contains(text, "newuidmap"), strings.Contains(text, "newgidmap"),
		strings.Contains(text, "cannot set up namespace"):
		return ExitUserNamespace
	case strings.Contains(text, "connection refused"):
		return ExitConnectionRefused
	case strings.Contains(text, "network is unreachable"), strings.Contains(text, "connection timed out"),
		strings.Contains(text, "connection reset"), strings.Contains(text, "could not resolve hostname"),
		strings.Contains(text, "no such host"):
		return ExitNetwork
	default:
		return ExitUnknown
	}
}

// ExitCauseAttribute records the classified cause.
func ExitCauseAttribute(cause ExitCause) slog.Attr {
	return slog.String("runner.exit.cause", string(cause))
}
