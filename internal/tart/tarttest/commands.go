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

// Commands fakes tart and ssh. It keeps the local VMs: `tart clone` adds a stopped one, `tart run` starts it,
// `tart stop` stops it, `tart delete` removes it, and `tart list --format json` lists them with the image, each with
// its state. `tart ip` returns IP. Every call is recorded as the program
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

	mu      sync.Mutex
	calls   []string
	starts  []Start
	ends    []chan int
	vms     []string
	running map[string]bool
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
	case "stop":
		delete(f.running, arguments[1])
	case "delete":
		f.vms = slices.DeleteFunc(f.vms, func(name string) bool { return name == arguments[1] })
		delete(f.running, arguments[1])
	case "ip":
		return f.IP + "\n", nil
	case "list":
		type entry struct {
			Name    string
			Source  string
			Running bool
			State   string
		}
		entries := []entry{
			{Name: f.Image, Source: "local", State: "stopped"},
			{Name: "ghcr.io/invented/macos:27.2", Source: "OCI", State: "stopped"},
		}
		for _, name := range f.vms {
			state := "stopped"
			if f.running[name] {
				state = "running"
			}
			entries = append(entries, entry{Name: name, Source: "local", Running: f.running[name], State: state})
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
	if arguments[0] == "run" {
		f.setRunning(arguments[len(arguments)-1])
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

// AddVM lists a running VM of that name, as a VM whose runner an earlier run started.
func (f *Commands) AddVM(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms = append(f.vms, name)
	f.setRunning(name)
}

// AddStoppedVM lists a stopped VM of that name, as a VM that a restart of the host or a failed removal left.
func (f *Commands) AddStoppedVM(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms = append(f.vms, name)
}

// StopVM stops the VM of that name and keeps it listed, as a VM whose deletion failed.
func (f *Commands) StopVM(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.running, name)
}

// setRunning marks the VM as running. The caller holds mu.
func (f *Commands) setRunning(name string) {
	if f.running == nil {
		f.running = map[string]bool{}
	}
	f.running[name] = true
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
