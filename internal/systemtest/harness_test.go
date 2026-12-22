//go:build system

package systemtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

const (
	imageName = "localhost/action-runner-scaler-system-test"
	// deadline bounds the wait for each step.
	deadline = 30 * time.Second
	// settling is how long a runner that must not start gets to start by mistake.
	settling = 3 * time.Second
)

// image is the reference of the stand-in runner image, with its digest.
var image string

func TestMain(m *testing.M) {
	var err error
	if image, err = buildImage(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func buildImage() (string, error) {
	if output, err := exec.Command("podman", "build", "--quiet", "--tag", imageName+":test", "image").CombinedOutput(); err != nil {
		return "", fmt.Errorf("build the runner image: %w\n%s", err, output)
	}
	digest, err := exec.Command("podman", "image", "inspect", "--format", "{{.Digest}}", imageName+":test").Output()
	if err != nil {
		return "", fmt.Errorf("read the digest of the runner image: %w", err)
	}
	return imageName + ":test@" + strings.TrimSpace(string(digest)), nil
}

// host is one scaler host of a test: a configuration, its containers and the service it talks to.
type host struct {
	name    string
	config  string
	service *service
	logs    *log
	// expected holds the events of level WARN and above that the test provokes.
	expected []string
	begun    []string
}

// newHost returns a host with the capacity that serves the classes. It has no container of its own yet.
func newHost(t *testing.T, capacity runner.Capacity, classes ...string) *host {
	t.Helper()
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	h := &host{name: "system-" + hex.EncodeToString(suffix), service: newService(), logs: &log{}}
	path, err := exec.LookPath("podman")
	if err != nil {
		t.Fatal(err)
	}
	var environment []string
	for _, name := range []string{"PATH", "HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "CONTAINER_CONNECTION"} {
		if value := os.Getenv(name); value != "" {
			environment = append(environment, name+"="+value)
		}
	}
	directory := t.TempDir()
	h.config = filepath.Join(directory, "config.json")
	content, err := json.Marshal(map[string]any{
		"organization_url":  "https://github.com/invented",
		"runner_group":      scaleset.DefaultRunnerGroup,
		"host":              h.name,
		"architecture":      map[string]string{"amd64": "X64", "arm64": "ARM64"}[runtime.GOARCH],
		"image":             image,
		"capacity":          map[string]int{"cpus": capacity.CPUs, "memory_gib": capacity.MemoryGiB},
		"classes":           classes,
		"github_app":        map[string]any{"client_id": "Iv1.invented", "installation_id": 7},
		"key_file":          writeKey(t, directory),
		"podman":            map[string]any{"path": path, "environment": environment},
		"runner_idle_delay": "1m",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.config, content, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, name := range h.containers(t, "--all") {
			podmanRun(t, "rm", "--force", "--time", "0", name)
		}
		if t.Failed() {
			t.Logf("log of the scaler:\n%s", h.logs)
		}
	})
	return h
}

func writeKey(t *testing.T, directory string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "app-key.pem")
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (h *host) dependencies(stdout io.Writer) cli.Dependencies {
	deps := cli.DefaultDependencies()
	deps.NewClientWithJWTProvider = func(scaleset.ClientWithJWTProviderConfig, scaleset.JWTProvider) (github.Client, error) {
		return h.service, nil
	}
	deps.Stdout = stdout
	return deps
}

// serve runs the scaler until the returned function stops it, as the service manager does. It returns once every
// class is served. The end of the test stops it too.
func (h *host) serve(t *testing.T, classes int) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	before := len(h.logs.events("scaleset.serving"))
	done := make(chan error, 1)
	go func() {
		done <- cli.Run(ctx, []string{"run", "--config", h.config}, h.dependencies(io.Discard), h.logs)
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run = %v, want nil after the stop", err)
		}
		h.checkLogs(t)
	})
	t.Cleanup(stop)
	eventually(t, "every class is served", func() bool { return len(h.logs.events("scaleset.serving")) == before+classes })
	return stop
}

// command runs another command of the scaler on the host and returns its standard output.
func (h *host) command(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout bytes.Buffer
	err := cli.Run(context.Background(), append(args, "--config", h.config, "--force"), h.dependencies(&stdout), t.Output())
	return stdout.String(), err
}

// checkLogs fails the test for each line of level WARN and above that it does not expect.
func (h *host) checkLogs(t *testing.T) {
	t.Helper()
	for _, record := range h.logs.records() {
		if record.Number >= 13 && !slices.Contains(h.expected, record.Event) {
			t.Errorf("unexpected log line %s at %s: %v", record.Event, record.Level, record.Attributes)
		}
	}
}

// containers returns the names of the containers of the host, only the running ones without --all.
func (h *host) containers(t *testing.T, options ...string) []string {
	t.Helper()
	arguments := append([]string{"ps", "--filter", "name=^" + h.name + "-", "--format", "{{.Names}}"}, options...)
	return strings.Fields(podmanRun(t, arguments...))
}

// next waits for a runner that has no job yet, gives it the oldest job of its class and returns its name.
func (h *host) next(t *testing.T) string {
	t.Helper()
	var name string
	eventually(t, "a runner is online for the next job", func() bool {
		for _, record := range h.logs.events("runner.online") {
			for _, candidate := range h.containers(t) {
				if runner.ID(candidate) == record.Attributes["runner.id"] && !slices.Contains(h.begun, candidate) {
					name = candidate
					return true
				}
			}
		}
		return false
	})
	h.begun = append(h.begun, name)
	h.service.begin(t, name)
	h.awaitEvent(t, "job.started", name)
	return name
}

// awaitEvent waits for an event of the runner in the log.
func (h *host) awaitEvent(t *testing.T, event, name string) {
	t.Helper()
	eventually(t, event+" of "+name, func() bool {
		return slices.ContainsFunc(h.logs.events(event), func(r record) bool { return r.Attributes["runner.id"] == runner.ID(name) })
	})
}

// finish ends the job of the runner as GitHub does: the completion reaches the scaler, then the container exits.
func (h *host) finish(t *testing.T, name string) {
	t.Helper()
	h.service.complete(t, name)
	h.awaitEvent(t, "job.completed", name)
	h.exit(t, name)
}

// exit ends the container of the runner.
func (h *host) exit(t *testing.T, name string) {
	t.Helper()
	podmanRun(t, "kill", "--signal", "USR1", name)
	eventually(t, "the container "+name+" is gone", func() bool { return !slices.Contains(h.containers(t, "--all"), name) })
}

// leave creates a container of the class that runs nothing: never started, or exited.
func (h *host) leave(t *testing.T, class, suffix string, started bool) string {
	t.Helper()
	name := h.name + "-" + class + "-" + suffix
	podmanRun(t, "create", "--name", name, "--label", podman.ClassLabel+"="+class, image, "true")
	if started {
		podmanRun(t, "start", "--attach", name)
	}
	return name
}

// loseStorage takes the container out of the storage index. Podman still lists it, as on a host found in that state.
func loseStorage(t *testing.T, name string) {
	t.Helper()
	id := strings.TrimSpace(podmanRun(t, "container", "inspect", "--format", "{{.Id}}", name))
	root := strings.TrimSpace(podmanRun(t, "info", "--format", "{{.Store.GraphRoot}}"))
	indexes, err := filepath.Glob(filepath.Join(root, "*-containers", "containers.json"))
	if err != nil || len(indexes) != 1 {
		t.Fatalf("storage indexes = %q, %v, want one", indexes, err)
	}
	content, err := os.ReadFile(indexes[0])
	if err != nil {
		t.Fatal(err)
	}
	var stored []map[string]any
	if err := json.Unmarshal(content, &stored); err != nil {
		t.Fatal(err)
	}
	kept := slices.DeleteFunc(slices.Clone(stored), func(c map[string]any) bool { return c["id"] == id })
	if len(kept) != len(stored)-1 {
		t.Fatalf("the storage index does not hold %s", name)
	}
	if content, err = json.Marshal(kept); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexes[0], content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func podmanRun(t *testing.T, arguments ...string) string {
	t.Helper()
	output, err := exec.Command("podman", arguments...).CombinedOutput()
	if err != nil {
		t.Fatalf("podman %s: %v\n%s", strings.Join(arguments, " "), err, output)
	}
	return string(output)
}

func eventually(t *testing.T, what string, reached func() bool) {
	t.Helper()
	for end := time.Now().Add(deadline); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if reached() {
			return
		}
	}
	t.Fatalf("not reached within %s: %s", deadline, what)
}

// record is one line of the log.
type record struct {
	Level      string         `json:"severity_text"`
	Number     int            `json:"severity_number"`
	Event      string         `json:"event_name"`
	Attributes map[string]any `json:"attributes"`
}

// log collects the lines of the scaler.
type log struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *log) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func (l *log) records() []record {
	var records []record
	for line := range strings.Lines(l.String()) {
		var parsed record
		if err := json.Unmarshal([]byte(line), &parsed); err == nil {
			records = append(records, parsed)
		}
	}
	return records
}

func (l *log) events(name string) []record {
	return slices.DeleteFunc(l.records(), func(r record) bool { return r.Event != name })
}
