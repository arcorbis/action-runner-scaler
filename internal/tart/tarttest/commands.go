package tarttest

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

// Start is one process started by the fake, with its standard input.
type Start struct {
	Call  string
	Input string
}

// Commands fakes tart and ssh. It keeps the local VMs: `tart clone` adds one, `tart delete` removes it, and
// `tart list --format json` lists them with the image. `tart ip` returns IP. Every call is recorded as the program
// path followed by its arguments, joined by spaces. Errs holds the error of a call, by the call's joined form.
// A call in Hang waits for its context and returns the context's error.
// A started process runs until End.
// Set the exported fields before the first call.
type Commands struct {
	// Image is the local VM listed beside the clones.
	Image     string
	IP        string
	SSHOutput string
	Errs      map[string]error
	Hang      map[string]bool

	mu     sync.Mutex
	calls  []string
	starts []Start
	ends   []chan int
	vms    []string
}

// Output records the call and answers it as the type comment states.
func (f *Commands) Output(ctx context.Context, path string, arguments ...string) (string, error) {
	call := join(path, arguments)
	f.mu.Lock()
	f.calls = append(f.calls, call)
	hang := f.Hang[call]
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return "", ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.Errs[call]; err != nil {
		return "", err
	}
	switch arguments[0] {
	case "clone":
		f.vms = append(f.vms, arguments[2])
	case "delete":
		f.vms = slices.DeleteFunc(f.vms, func(name string) bool { return name == arguments[1] })
	case "ip":
		return f.IP + "\n", nil
	case "list":
		type entry struct {
			Name   string
			Source string
		}
		entries := []entry{{Name: f.Image, Source: "local"}, {Name: "ghcr.io/invented/macos:27.2", Source: "OCI"}}
		for _, name := range f.vms {
			entries = append(entries, entry{Name: name, Source: "local"})
		}
		text, err := json.Marshal(entries)
		return string(text), err
	}
	return "", nil
}

// Start records the process and returns its exit code channel, which End feeds.
func (f *Commands) Start(path string, arguments []string, input string, output io.Writer) (<-chan int, error) {
	call := join(path, arguments)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	if err := f.Errs[call]; err != nil {
		return nil, err
	}
	if output != nil {
		_, _ = io.WriteString(output, f.SSHOutput)
	}
	end := make(chan int, 1)
	f.starts = append(f.starts, Start{Call: call, Input: input})
	f.ends = append(f.ends, end)
	return end, nil
}

// Supervise runs the session in the test process over fake Tart and SSH commands.
func (f *Commands) Supervise(runtime *tart.Runtime, address netip.Addr, request runner.Request) (<-chan struct{}, error) {
	status, err := runtime.StartRunnerSession(address, request)
	if err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		<-status
		close(exited)
	}()
	return exited, nil
}

// End ends the nth started process with the exit code.
func (f *Commands) End(n, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ends[n] <- code
	close(f.ends[n])
}

// AddVM lists a VM of that name, as a VM left by an earlier run.
func (f *Commands) AddVM(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms = append(f.vms, name)
}

// Calls returns the calls, in order.
func (f *Commands) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Starts returns the started processes, in order.
func (f *Commands) Starts() []Start {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

// VMs returns the names of the clones still listed.
func (f *Commands) VMs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.vms)
}

func join(path string, arguments []string) string {
	return strings.Join(append([]string{path}, arguments...), " ")
}
