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

	"github.com/sigstore/sigstore-go/pkg/root"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
)

type fakeProvenance struct{ err error }

func (f fakeProvenance) Verify(context.Context, string) error { return f.err }

type updateHarness struct {
	t        *testing.T
	server   *httptest.Server
	path     string
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	deps     cli.Dependencies
	mu       sync.Mutex
	paths    []string
	commands []string
	restart  error
}

// newUpdateHarness serves the release tag with a new binary and installs an old binary under a symlink.
func newUpdateHarness(t *testing.T, tag, goos, goarch string) *updateHarness {
	t.Helper()
	h := &updateHarness{t: t}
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
	h.deps = cli.Dependencies{
		HTTPClient:   h.server.Client(),
		APIBase:      h.server.URL,
		Executable:   func() (string, error) { return link, nil },
		EvalSymlinks: filepath.EvalSymlinks,
		GOOS:         goos,
		GOARCH:       goarch,
		Getuid:       func() int { return 501 },
		Version:      "v1.0.0",
		Stdout:       &h.stdout,
		Provenance:   fakeProvenance{},
		RunCommand: func(_ context.Context, name string, args ...string) error {
			h.commands = append(h.commands, strings.Join(append([]string{name}, args...), " "))
			return h.restart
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
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if got := h.stdout.String(); got != "updated v1.0.0 -> v1.1.0\n" {
		t.Errorf("stdout = %q", got)
	}
	if got := h.binary(); got != "new binary" {
		t.Errorf("binary = %q, want the new one behind the symlink", got)
	}
	if want := []string{"launchctl kickstart -k gui/501/io.github.arcorbis.action-runner-scaler"}; fmt.Sprint(h.commands) != fmt.Sprint(want) {
		t.Errorf("commands = %v, want %v", h.commands, want)
	}
}

func TestUpdateLinux(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	if err := h.run(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"systemctl --user restart action-runner-scaler.service"}; fmt.Sprint(h.commands) != fmt.Sprint(want) {
		t.Errorf("commands = %v, want %v", h.commands, want)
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
	if len(h.commands) != 0 || h.binary() != "old binary" {
		t.Errorf("commands = %v, binary = %q, want neither a restart nor a change", h.commands, h.binary())
	}
}

func TestUpdateRestartFailure(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "darwin", "arm64")
	h.restart = errors.New("exit status 113")
	err := h.run()
	if err == nil {
		t.Fatal("restart failure ignored")
	}
	for _, want := range []string{"installed", "did not restart", "launchctl kickstart -k gui/501/io.github.arcorbis.action-runner-scaler", "exit status 113"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if h.binary() != "new binary" {
		t.Error("binary was not installed")
	}
	if got := h.stdout.String(); got != "updated v1.0.0 -> v1.1.0\n" {
		t.Errorf("stdout = %q", got)
	}
}

func TestUpdateProvenanceFailure(t *testing.T) {
	h := newUpdateHarness(t, "v1.1.0", "linux", "amd64")
	h.deps.Provenance = fakeProvenance{err: errors.New("refused")}
	err := h.run()
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("error = %v", err)
	}
	if h.binary() != "old binary" || len(h.commands) != 0 || h.stdout.Len() != 0 {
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
		if len(h.paths) != 0 || len(h.commands) != 0 {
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
