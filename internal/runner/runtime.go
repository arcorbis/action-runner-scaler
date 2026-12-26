package runner

import (
	"context"
	"fmt"
	"log/slog"
)

// redacted stands for the JIT configuration wherever a request is printed.
const redacted = "[redacted]"

// Request is what a runtime needs to run one runner: its unique name, its size class, its image and its JIT configuration.
// The JIT configuration is a secret: a runtime keeps it out of every argument, error and log line.
type Request struct {
	Name      string
	Class     Class
	Image     string
	JITConfig string
	// Online is called once when the runner establishes a session with GitHub. Nil ignores readiness.
	Online func()
	// Job returns the log attributes of the job that the runner took, or none while it took none. Nil knows no job.
	Job func() []slog.Attr
}

// Format prints the request without its JIT configuration, whatever the verb.
func (r Request) Format(state fmt.State, _ rune) {
	fmt.Fprintf(state, "{Name:%s Class:%s Image:%s JITConfig:%s}", r.Name, r.Class.Name, r.Image, redacted)
}

// LogValue logs the request without its JIT configuration.
func (r Request) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("name", r.Name),
		slog.String("class", string(r.Class.Name)),
		slog.String("image", r.Image),
		slog.String("jit_config", redacted),
	)
}

// Runtime runs and supervises runners.
type Runtime interface {
	// Run returns once the runner is started; exited is closed when it ends.
	Run(ctx context.Context, request Request) (exited <-chan struct{}, err error)
	// Stop removes the runner of that name, running or not. A missing runner is no error.
	Stop(ctx context.Context, name string) error
	// Wait returns a channel that is closed when the runner of that name is gone.
	Wait(ctx context.Context, name string) (<-chan struct{}, error)
	// List returns the names of the runners of a size class, running or not.
	List(ctx context.Context, class ClassName) ([]string, error)
}

// DeadLister is a Runtime that can name the runners of a size class that no longer run. Their containers or VMs
// are left behind by a crash or a failed start, and never take a job.
type DeadLister interface {
	ListDead(ctx context.Context, class ClassName) ([]string, error)
}
