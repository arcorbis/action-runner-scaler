package tarttest

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

// Start is one process started by the fake, or one that read an input, with that input.
type Start struct {
	Call  string
	Input string
}

// Commands fakes tart and ssh. It keeps the local VMs: `tart clone` adds a stopped one, `tart run` starts it,
// `tart stop` stops it, `tart delete` removes it, and `tart list --format json` lists them with the image, each with
// its state. `tart ip` returns IP. Every call is recorded as the program
// path followed by its arguments, joined by spaces. Errs holds the error of a call, by the call's joined form.
// A call in Hang waits for its context and returns the context's error.
// A started process runs until End, a `tart run` also until `tart stop` of its VM.
// `tart rename` renames a VM, and `tart get` reports four CPUs. Input and Pipe answer as Output does.
// Outputs holds the output of a call, by its joined form. A call whose context ended fails, as a program that does not
// start. With Linger, the process of `tart run` outlives `tart stop`.
// Set the exported fields before the first call.
type Commands struct {
	// Image is the local VM listed beside the clones.
	Image     string
	IP        string
	SSHOutput string
	Errs      map[string]error
	Hang      map[string]bool
	Outputs   map[string]string
	// Delay is how long a call takes before its answer.
	Delay  map[string]time.Duration
	Linger bool

	mu      sync.Mutex
	calls   []string
	starts  []Start
	ends    []chan int
	ended   []bool
	inputs  []Start
	vms     []string
	running map[string]bool
}

// Output records the call and answers it as the type comment states.
func (f *Commands) Output(ctx context.Context, path string, arguments ...string) (string, error) {
	call := join(path, arguments)
	f.mu.Lock()
	f.calls = append(f.calls, call)
	hang, delay := f.Hang[call], f.Delay[call]
	f.mu.Unlock()
	time.Sleep(delay)
	if hang {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.Errs[call]; err != nil {
		return "", err
	}
	if output, ok := f.Outputs[call]; ok {
		return output, nil
	}
	switch arguments[0] {
	case "clone":
		f.vms = append(f.vms, arguments[2])
	case "stop":
		delete(f.running, arguments[1])
		for n, start := range f.starts {
			if !f.Linger && start.Call == join(path, []string{"run", "--no-graphics", arguments[1]}) {
				f.end(n, 0)
			}
		}
	case "rename":
		if index := slices.Index(f.vms, arguments[1]); index >= 0 {
			f.vms[index] = arguments[2]
		}
	case "get":
		return `{"CPU":4}`, nil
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
	f.ended = append(f.ended, false)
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
	f.end(n, code)
}

// end ends the nth started process once. The caller holds mu.
func (f *Commands) end(n, code int) {
	if f.ended[n] {
		return
	}
	f.ended[n] = true
	f.ends[n] <- code
	close(f.ends[n])
}

// Input records the call with its input and answers it as Output does.
func (f *Commands) Input(ctx context.Context, input, path string, arguments ...string) (string, error) {
	f.mu.Lock()
	f.inputs = append(f.inputs, Start{Call: join(path, arguments), Input: input})
	f.mu.Unlock()
	return f.Output(ctx, path, arguments...)
}

// Pipe records both programs as one call, `from | to`, and answers it by that form.
func (f *Commands) Pipe(ctx context.Context, from, to []string) error {
	call := strings.Join(from, " ") + " | " + strings.Join(to, " ")
	f.mu.Lock()
	f.calls = append(f.calls, call)
	hang, err := f.Hang[call], f.Errs[call]
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	return err
}

// Inputs returns the calls that read an input, in order.
func (f *Commands) Inputs() []Start {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.inputs)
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
