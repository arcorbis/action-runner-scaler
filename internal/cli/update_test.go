package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigstore/sigstore-go/pkg/root"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

type fakeProvenance struct{ err error }

func (f fakeProvenance) Verify(context.Context, string) error { return f.err }

type updateHarness struct {
	t        *testing.T
	server   *httptest.Server
	path     string
	home     string
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	deps     cli.Dependencies
	mu       sync.Mutex
	paths    []string
	commands []string
	runs     map[string]int
	// results returns the error of the nth run of a command, counted from 1 per command string. Nil succeeds every run.
	results func(command string, n int) error
	// sleeps records the durations of the fake sleep. It fails after 100 calls, so a loop without a limit ends.
	sleeps []time.Duration
}

// failOn makes every run of a command that contains substr fail with err.
func (h *updateHarness) failOn(substr string, err error) {
	h.results = func(command string, _ int) error {
		if strings.Contains(command, substr) {
			return err
		}
		return nil
	}
}

// Commands of the darwin agent of user 501 and of the home directory of the harness.
const (
	agentPrint     = "launchctl print gui/501/io.github.arcorbis.action-runner-scaler"
	agentBootout   = "launchctl bootout gui/501/io.github.arcorbis.action-runner-scaler"
	errSleepLimit  = "sleep limit"
	agentNotLoaded = "Could not find service"
)

// agentGoneAt makes the nth run of the print command fail: launchd no longer holds the agent from then on.
func agentGoneAt(n int) func(string, int) error {
	return func(command string, runs int) error {
		if command == agentPrint && runs == n {
			return errors.New(agentNotLoaded)
		}
		return nil
	}
}

// newUpdateHarness serves the release tag with a new binary and installs an old binary under a symlink.
func newUpdateHarness(t *testing.T, tag, goos, goarch string) *updateHarness {
	t.Helper()
	h := &updateHarness{t: t, runs: make(map[string]int)}
	binary := []byte("new binary")
	sum := sha256.Sum256(binary)
	name := "action-runner-scaler_" + goos + "_" + goarch
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.paths = append(h.paths, r.URL.Path)
		h.mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/arcorbis/action-runner-scaler/releases/"):
			fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":%q},{"name":"SHA256SUMS","browser_download_url":%q}]}`,
				tag, name, h.server.URL+"/binary", h.server.URL+"/sums")
		case r.URL.Path == "/binary":
			_, _ = w.Write(binary)
		case r.URL.Path == "/sums":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), name)
		default:
			http.NotFound(w, r)
		}
	})
	h.server = httptest.NewServer(mux)
	t.Cleanup(h.server.Close)

	dir := t.TempDir()
	h.path = filepath.Join(dir, "scaler-1")
	if err := os.WriteFile(h.path, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(h.path, link); err != nil {
		t.Fatal(err)
	}
	h.home = t.TempDir()
	for _, file := range []string{launchd.Path(h.home), systemd.Path(h.home)} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("unit"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.deps = cli.Dependencies{
		HTTPClient:   h.server.Client(),
		APIBase:      h.server.URL,
		Executable:   func() (string, error) { return link, nil },
		EvalSymlinks: filepath.EvalSymlinks,
		GOOS:         goos,
		GOARCH:       goarch,
		Getuid:       func() int { return 501 },
		UserHomeDir:  func() (string, error) { return h.home, nil },
		Version:      "v1.0.0",
		Stdout:       &h.stdout,
		Provenance:   fakeProvenance{},
		RunCommand: func(_ context.Context, name string, args ...string) error {
			cmd := strings.Join(append([]string{name}, args...), " ")
			h.commands = append(h.commands, cmd)
			h.runs[cmd]++
			if h.results != nil {
				return h.results(cmd, h.runs[cmd])
			}
			return nil
		},
		Sleep: func(_ context.Context, d time.Duration) error {
			h.sleeps = append(h.sleeps, d)
			if len(h.sleeps) > 100 {
				return errors.New(errSleepLimit)
			}
			return nil
		},
	}
	return h
}

func (h *updateHarness) run(args ...string) error {
	return cli.Run(context.Background(), append([]string{"update"}, args...), h.deps, &h.stderr)
}

func (h *updateHarness) binary() string {
	data, err := os.ReadFile(h.path)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(data)
}

func TestUpdateDarwin(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "darwin", "arm64")
	h.results = agentGoneAt(2)
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if got := h.stdout.String(); got != "updated v1.0.0 -> v1.1.0\n" {
		t.Errorf("stdout = %q", got)
	}
	if got := h.binary(); got != "new binary" {
		t.Errorf("binary = %q, want the new one behind the symlink", got)
	}
	want := []string{
		agentPrint,
		agentBootout,
		agentPrint,
		"launchctl bootstrap gui/501 " + launchd.Path(h.home),
	}
	if fmt.Sprint(h.commands) != fmt.Sprint(want) {
		t.Errorf("commands = %v, want %v", h.commands, want)
	}
}

// TestUpdateDarwinWait covers the wait for launchd to unload the agent, then the bootstrap tries.
// The check runs first, then bootout, then the polls, then the bootstrap runs. The word bootstrap stands for the bootstrap command.
func TestUpdateDarwinWait(t *testing.T) {
	const failed = "exit status 5"
	bootstrapFails := func(n int) func(string, int) error {
		return func(command string, runs int) error {
			if strings.HasPrefix(command, "launchctl bootstrap") && runs <= n {
				return errors.New(failed)
			}
			return agentGoneAt(2)(command, runs)
		}
	}
	// run lists the check, the bootout, the polls and the tail.
	run := func(polls int, tail ...string) []string {
		return append(append([]string{agentPrint, agentBootout}, repeat(polls, agentPrint)...), tail...)
	}
	for _, tc := range []struct {
		name    string
		results func(string, int) error
		want    []string
		sleeps  []time.Duration
		wantErr []string
	}{
		{
			name:    "agent gone at once",
			results: agentGoneAt(2),
			want:    run(1, "bootstrap"),
		},
		{
			name:    "agent gone on the third poll",
			results: agentGoneAt(4),
			want:    run(3, "bootstrap"),
			sleeps:  repeat(2, 500*time.Millisecond),
		},
		{
			name:    "agent never gone",
			results: nil,
			want:    run(21),
			sleeps:  repeat(20, 500*time.Millisecond),
			wantErr: []string{"installed", "did not restart", "did not unload within 10s", "bootstrap"},
		},
		{
			name:    "bootstrap fails twice then works",
			results: bootstrapFails(2),
			want:    run(1, "bootstrap", "bootstrap", "bootstrap"),
			sleeps:  repeat(2, 2*time.Second),
		},
		{
			name:    "bootstrap always fails",
			results: bootstrapFails(3),
			want:    run(1, "bootstrap", "bootstrap", "bootstrap"),
			sleeps:  repeat(2, 2*time.Second),
			wantErr: []string{"installed", "did not restart", failed, "bootstrap"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newUpdateHarness(t, "v1.1.0", "darwin", "arm64")
			h.results = tc.results
			bootstrap := "launchctl bootstrap gui/501 " + launchd.Path(h.home)
			want := make([]string, len(tc.want))
			for i, command := range tc.want {
				want[i] = command
				if command == "bootstrap" {
					want[i] = bootstrap
				}
			}
			err := h.run()
			if len(tc.wantErr) == 0 && err != nil {
				t.Fatal(err)
			}
			for _, wantErr := range tc.wantErr {
				if wantErr == "bootstrap" {
					wantErr = bootstrap
				}
				if err == nil || !strings.Contains(err.Error(), wantErr) {
					t.Errorf("error %v does not contain %q", err, wantErr)
				}
			}
			if fmt.Sprint(h.commands) != fmt.Sprint(want) {
				t.Errorf("commands = %v, want %v", h.commands, want)
			}
			if fmt.Sprint(h.sleeps) != fmt.Sprint(tc.sleeps) {
				t.Errorf("sleeps = %v, want %v", h.sleeps, tc.sleeps)
			}
		})
	}
}

// repeat returns n copies of v.
func repeat[T any](n int, v T) []T {
	out := make([]T, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func TestUpdateLinux(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl --user cat action-runner-scaler.service", "systemctl --user restart action-runner-scaler.service"}
	if fmt.Sprint(h.commands) != fmt.Sprint(want) || len(h.sleeps) != 0 {
		t.Errorf("commands = %v, sleeps = %v, want %v and none", h.commands, h.sleeps, want)
	}
}

func TestUpdateNoRestart(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	if err := h.run("--no-restart"); err != nil {
		t.Fatal(err)
	}
	if len(h.commands) != 0 {
		t.Errorf("commands = %v, want none", h.commands)
	}
	if got := h.stdout.String(); got != "updated v1.0.0 -> v1.1.0\n" {
		t.Errorf("stdout = %q", got)
	}
}

func TestUpdateNoRestartSkipsChecks(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "darwin", "arm64")
	h.failOn("launchctl", errors.New("refused"))
	h.deps.Getuid = func() int { return 0 }
	if err := os.Remove(launchd.Path(h.home)); err != nil {
		t.Fatal(err)
	}
	if err := h.run("--no-restart"); err != nil {
		t.Fatal(err)
	}
	if len(h.commands) != 0 || h.binary() != "new binary" {
		t.Errorf("commands = %v, binary = %q", h.commands, h.binary())
	}
}

// requireNothingInstalled checks that a refused check left the binary and the network untouched.
func (h *updateHarness) requireNothingInstalled(err error, wants ...string) {
	h.t.Helper()
	if err == nil {
		h.t.Fatal("failed check ignored")
	}
	for _, want := range append(wants, "nothing installed") {
		if !strings.Contains(err.Error(), want) {
			h.t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if h.binary() != "old binary" || len(h.paths) != 0 || h.stdout.Len() != 0 {
		h.t.Errorf("binary = %q, requests = %v, stdout = %q", h.binary(), h.paths, h.stdout.String())
	}
}

func TestUpdateCheckCommandFailure(t *testing.T) {
	for _, tc := range []struct{ goos, goarch, command string }{
		{"darwin", "arm64", "launchctl print gui/501/io.github.arcorbis.action-runner-scaler"},
		{"linux", "amd64", "systemctl --user cat action-runner-scaler.service"},
	} {
		h := newUpdateHarness(t, "v1.1.0", tc.goos, tc.goarch)
		h.failOn(tc.command, errors.New("exit status 113"))
		err := h.run()
		h.requireNothingInstalled(err, tc.command, "exit status 113")
		if len(h.commands) != 1 {
			t.Errorf("%s: commands = %v, want only the check", tc.goos, h.commands)
		}
	}
}

func TestUpdateServiceFileMissing(t *testing.T) {
	for _, tc := range []struct{ goos, goarch string }{{"darwin", "arm64"}, {"linux", "amd64"}} {
		h := newUpdateHarness(t, "v1.1.0", tc.goos, tc.goarch)
		file := launchd.Path(h.home)
		if tc.goos == "linux" {
			file = systemd.Path(h.home)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		h.requireNothingInstalled(h.run(), file)
		if len(h.commands) != 0 {
			t.Errorf("%s: commands = %v, want none", tc.goos, h.commands)
		}
	}
}

func TestUpdateRefusesRootOnDarwin(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "darwin", "arm64")
	h.deps.Getuid = func() int { return 0 }
	h.requireNothingInstalled(h.run(), "root")
	if len(h.commands) != 0 {
		t.Errorf("commands = %v, want none", h.commands)
	}
}

func TestUpdateVersionFlag(t *testing.T) {
	h := newUpdateHarness(t, "v0.9.0", "linux", "amd64")
	if err := h.run("--version", "v0.9.0"); err != nil {
		t.Fatal(err)
	}
	if h.paths[0] != "/repos/arcorbis/action-runner-scaler/releases/tags/v0.9.0" {
		t.Errorf("first request = %q", h.paths[0])
	}
	if got := h.stdout.String(); got != "updated v1.0.0 -> v0.9.0\n" {
		t.Errorf("stdout = %q", got)
	}
}

func TestUpdateAlreadyCurrent(t *testing.T) {
	h := newUpdateHarness(t, "v1.0.0", "linux", "amd64")
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if got := h.stdout.String(); got != "already at v1.0.0\n" {
		t.Errorf("stdout = %q", got)
	}
	if want := []string{"systemctl --user cat action-runner-scaler.service"}; fmt.Sprint(h.commands) != fmt.Sprint(want) || h.binary() != "old binary" {
		t.Errorf("commands = %v, binary = %q, want only the check and no change", h.commands, h.binary())
	}
}

func TestUpdateBootoutFailure(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "darwin", "arm64")
	h.failOn("bootout", errors.New("exit status 113"))
	err := h.run()
	if err == nil {
		t.Fatal("restart failure ignored")
	}
	for _, want := range []string{
		"installed", "did not restart", "exit status 113",
		"launchctl bootout gui/501/io.github.arcorbis.action-runner-scaler",
		"launchctl bootstrap gui/501 " + launchd.Path(h.home),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if len(h.commands) != 2 {
		t.Errorf("commands = %v, want the check and the bootout", h.commands)
	}
	if h.binary() != "new binary" {
		t.Error("binary was not installed")
	}
	if got := h.stdout.String(); got != "updated v1.0.0 -> v1.1.0\n" {
		t.Errorf("stdout = %q", got)
	}
}

func TestUpdateBootstrapFailure(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "darwin", "arm64")
	h.results = func(command string, n int) error {
		if strings.HasPrefix(command, "launchctl bootstrap") {
			return errors.New("exit status 5")
		}
		return agentGoneAt(2)(command, n)
	}
	err := h.run()
	if err == nil {
		t.Fatal("restart failure ignored")
	}
	for _, want := range []string{"installed", "did not restart", "exit status 5", "launchctl bootstrap gui/501 " + launchd.Path(h.home)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "bootout") {
		t.Errorf("error %q names the bootout that succeeded", err)
	}
	if len(h.commands) != 6 || len(h.sleeps) != 2 {
		t.Errorf("commands = %v, sleeps = %v, want the check, bootout, wait, and 3 bootstraps", h.commands, h.sleeps)
	}
}

func TestUpdateUnsupportedOS(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "windows", "amd64")
	err := h.run()
	h.requireNothingInstalled(err, "windows")
	if len(h.commands) != 0 {
		t.Errorf("commands = %v, want none", h.commands)
	}
}

func TestUpdateProvenanceFailure(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	h.deps.Provenance = fakeProvenance{err: errors.New("refused")}
	err := h.run()
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("error = %v", err)
	}
	if h.binary() != "old binary" || len(h.commands) != 1 || h.stdout.Len() != 0 {
		t.Errorf("binary = %q, commands = %v, stdout = %q", h.binary(), h.commands, h.stdout.String())
	}
}

// TestUpdateDefaultProvenance checks that the dependencies build the Sigstore verifier: the server has no attestation.
func TestUpdateDefaultProvenance(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	h.deps.Provenance = nil
	trusted, err := root.NewTrustedRootFromPath("../service/testdata/trusted_root.json")
	if err != nil {
		t.Fatal(err)
	}
	h.deps.TrustedMaterial = func() (root.TrustedMaterial, error) { return trusted, nil }
	err = h.run()
	if err == nil || !strings.Contains(err.Error(), "attestation") {
		t.Fatalf("error = %v, want an attestation failure", err)
	}
	last := h.paths[len(h.paths)-1]
	if !strings.HasPrefix(last, "/repos/arcorbis/action-runner-scaler/attestations/sha256:") {
		t.Errorf("last request = %q", last)
	}
	if h.binary() != "old binary" {
		t.Error("binary replaced")
	}
}

func TestUpdateArguments(t *testing.T) {
	for _, args := range [][]string{{"extra"}, {"--version", "1.2.3"}, {"--version", "latest"}, {"--bogus"}} {
		h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
		if err := h.run(args...); err == nil {
			t.Errorf("args %v accepted", args)
		}
		if len(h.paths) != 0 || len(h.commands) != 0 || h.binary() != "old binary" {
			t.Errorf("args %v: requests %v, commands %v", args, h.paths, h.commands)
		}
	}
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	if err := h.run("-h"); err != nil {
		t.Errorf("-h: %v", err)
	}
}

func TestUpdateExecutableErrors(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	h.deps.Executable = func() (string, error) { return "", errors.New("no executable") }
	if err := h.run(); err == nil || !strings.Contains(err.Error(), "no executable") {
		t.Errorf("error = %v", err)
	}
	h = newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	h.deps.EvalSymlinks = func(string) (string, error) { return "", errors.New("no link") }
	if err := h.run(); err == nil || !strings.Contains(err.Error(), "no link") {
		t.Errorf("error = %v", err)
	}
}

func TestUsageMentionsUpdate(t *testing.T) {
	err := cli.Run(context.Background(), nil, cli.Dependencies{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "update [--version vX.Y.Z] [--no-restart]") {
		t.Errorf("error = %v", err)
	}
}
