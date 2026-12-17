package service_test

import (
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

	"github.com/arcorbis/action-runner-scaler/internal/service"
	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

const testRepo = "/repos/arcorbis/action-runner-scaler"

// fakeProvenance records the digests it is asked about and runs an optional check at that moment.
type fakeProvenance struct {
	digests []string
	err     error
	during  func()
}

func (f *fakeProvenance) Verify(_ context.Context, digest string) error {
	f.digests = append(f.digests, digest)
	if f.during != nil {
		f.during()
	}
	return f.err
}

// fakeGitHub serves one release.
type fakeGitHub struct {
	tag       string
	binary    []byte
	sums      string // "" builds a correct SHA256SUMS
	noBinary  bool
	noSums    bool
	sumsCode  int
	mu        sync.Mutex
	requests  []*http.Request
	downloads int
	server    *httptest.Server
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newFakeGitHub(t *testing.T, tag string, binary []byte) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{tag: tag, binary: binary}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Clone(context.Background()))
		f.mu.Unlock()
		switch {
		case r.URL.Path == testRepo+"/releases/latest" || r.URL.Path == testRepo+"/releases/tags/"+f.tag:
			f.writeRelease(w)
		case r.URL.Path == "/download/binary":
			f.countDownload()
			_, _ = w.Write(f.binary)
		case r.URL.Path == "/download/sums":
			f.countDownload()
			if f.sumsCode != 0 {
				http.Error(w, "gone", f.sumsCode)
				return
			}
			sums := f.sums
			if sums == "" {
				sums = digestOf(f.binary) + "  action-runner-scaler_linux_amd64\n" + strings.Repeat("0", 64) + "  action-runner-scaler_linux_arm64\n"
			}
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeGitHub) countDownload() {
	f.mu.Lock()
	f.downloads++
	f.mu.Unlock()
}

func (f *fakeGitHub) writeRelease(w http.ResponseWriter) {
	var assets []string
	if !f.noBinary {
		assets = append(assets, fmt.Sprintf(`{"name":"action-runner-scaler_linux_amd64","browser_download_url":%q}`, f.server.URL+"/download/binary"))
		assets = append(assets, fmt.Sprintf(`{"name":"action-runner-scaler_darwin_arm64","browser_download_url":%q}`, f.server.URL+"/download/other"))
	}
	if !f.noSums {
		assets = append(assets, fmt.Sprintf(`{"name":"SHA256SUMS","browser_download_url":%q}`, f.server.URL+"/download/sums"))
	}
	fmt.Fprintf(w, `{"tag_name":%q,"assets":[%s]}`, f.tag, strings.Join(assets, ","))
}

func (f *fakeGitHub) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var paths []string
	for _, r := range f.requests {
		paths = append(paths, r.URL.Path)
	}
	return paths
}

// target writes an old binary in a fresh directory and returns its path.
func target(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "action-runner-scaler")
	if err := os.WriteFile(path, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func config(f *fakeGitHub, path string, provenance service.Provenance) service.UpdateConfig {
	return service.UpdateConfig{
		Client:     f.server.Client(),
		APIBase:    f.server.URL,
		Version:    "v1.0.0",
		GOOS:       "linux",
		GOARCH:     "amd64",
		TargetPath: path,
		Provenance: provenance,
	}
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestRunInstallsLatest(t *testing.T) {
	binary := []byte("new binary")
	f := newFakeGitHub(t, "v1.1.0", binary)
	path := target(t)
	provenance := &fakeProvenance{}
	provenance.during = func() {
		// The temporary file sits next to the target while the provenance is checked.
		if names := entries(t, filepath.Dir(path)); len(names) != 2 {
			t.Errorf("directory during verification = %v, want the target and one temporary file", names)
		}
	}
	result, err := service.Update(context.Background(), config(f, path, provenance))
	if err != nil {
		t.Fatal(err)
	}
	if result != (service.UpdateResult{Tag: "v1.1.0", Updated: true}) {
		t.Errorf("result = %+v", result)
	}
	if got := content(t, path); got != "new binary" {
		t.Errorf("binary = %q, want the new content", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, want 0755", info.Mode().Perm())
	}
	if names := entries(t, filepath.Dir(path)); len(names) != 1 {
		t.Errorf("directory = %v, want only the target", names)
	}
	if len(provenance.digests) != 1 || provenance.digests[0] != digestOf(binary) {
		t.Errorf("provenance digests = %v, want [%s]", provenance.digests, digestOf(binary))
	}
	if got := f.paths()[0]; got != testRepo+"/releases/latest" {
		t.Errorf("first request = %q, want the latest release", got)
	}
}

func TestRunRequestHeaders(t *testing.T) {
	f := newFakeGitHub(t, "v1.1.0", []byte("new"))
	if _, err := service.Update(context.Background(), config(f, target(t), &fakeProvenance{})); err != nil {
		t.Fatal(err)
	}
	r := f.requests[0]
	if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
		t.Errorf("Accept = %q", got)
	}
	if got := r.Header.Get("User-Agent"); got != "action-runner-scaler/v1.0.0" {
		t.Errorf("User-Agent = %q", got)
	}
	if got := r.Header.Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want none", got)
	}
}

func TestRunRequestedVersion(t *testing.T) {
	f := newFakeGitHub(t, "v0.9.0", []byte("new"))
	cfg := config(f, target(t), &fakeProvenance{})
	cfg.Requested = "v0.9.0"
	result, err := service.Update(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if result.Tag != "v0.9.0" || !result.Updated {
		t.Errorf("result = %+v", result)
	}
	if got := f.paths()[0]; got != testRepo+"/releases/tags/v0.9.0" {
		t.Errorf("first request = %q, want the tag release", got)
	}
}

func TestRunRejectsBadVersion(t *testing.T) {
	for _, requested := range []string{"1.2.3", "v1.2", "v1.2.3-rc1", "v1.2.3/../x", "latest", " v1.2.3", "v1.2.3\n"} {
		f := newFakeGitHub(t, "v1.2.3", []byte("new"))
		cfg := config(f, target(t), &fakeProvenance{})
		cfg.Requested = requested
		if _, err := service.Update(context.Background(), cfg); err == nil {
			t.Errorf("version %q accepted", requested)
		}
		if len(f.paths()) != 0 {
			t.Errorf("version %q reached the server: %v", requested, f.paths())
		}
	}
}

func TestRunSameVersion(t *testing.T) {
	f := newFakeGitHub(t, "v1.0.0", []byte("new"))
	path := target(t)
	provenance := &fakeProvenance{}
	result, err := service.Update(context.Background(), config(f, path, provenance))
	if err != nil {
		t.Fatal(err)
	}
	if result != (service.UpdateResult{Tag: "v1.0.0"}) {
		t.Errorf("result = %+v, want not updated", result)
	}
	if f.downloads != 0 || len(provenance.digests) != 0 {
		t.Errorf("downloads = %d, provenance = %v, want none", f.downloads, provenance.digests)
	}
	if got := content(t, path); got != "old binary" {
		t.Errorf("binary = %q, want unchanged", got)
	}
}

func TestRunDevVersionAlwaysUpdates(t *testing.T) {
	f := newFakeGitHub(t, "v1.0.0", []byte("new"))
	cfg := config(f, target(t), &fakeProvenance{})
	cfg.Version = "dev"
	result, err := service.Update(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Updated {
		t.Errorf("result = %+v, want updated", result)
	}
}

func TestRunFailuresLeaveTheOldBinary(t *testing.T) {
	good := []byte("new binary")
	wrongSum := strings.Repeat("a", 64) + "  action-runner-scaler_linux_amd64\n"
	tests := []struct {
		name       string
		arrange    func(f *fakeGitHub, cfg *service.UpdateConfig)
		provenance error
		want       string
	}{
		{"missing asset", func(f *fakeGitHub, _ *service.UpdateConfig) { f.noBinary = true }, nil, "action-runner-scaler_linux_amd64"},
		{"missing sums", func(f *fakeGitHub, _ *service.UpdateConfig) { f.noSums = true }, nil, "SHA256SUMS"},
		{"sums download fails", func(f *fakeGitHub, _ *service.UpdateConfig) { f.sumsCode = 500 }, nil, "SHA256SUMS"},
		{"no line for the asset", func(f *fakeGitHub, _ *service.UpdateConfig) { f.sums = digestOf(good) + "  other\n" }, nil, "no checksum"},
		{"checksum mismatch", func(f *fakeGitHub, _ *service.UpdateConfig) { f.sums = wrongSum }, nil, "checksum"},
		{"malformed line", func(f *fakeGitHub, _ *service.UpdateConfig) { f.sums = "zz  action-runner-scaler_linux_amd64\n" }, nil, "malformed"},
		{"uppercase digest", func(f *fakeGitHub, _ *service.UpdateConfig) {
			f.sums = strings.ToUpper(digestOf(good)) + "  action-runner-scaler_linux_amd64\n"
		}, nil, "malformed"},
		{"release tag is not a version", func(f *fakeGitHub, _ *service.UpdateConfig) { f.tag = "latest" }, nil, "latest"},
		{"binary too large", func(_ *fakeGitHub, cfg *service.UpdateConfig) { cfg.MaxBinaryBytes = 4 }, nil, "exceeds"},
		{"sums too large", func(_ *fakeGitHub, cfg *service.UpdateConfig) { cfg.MaxSumsBytes = 4 }, nil, "exceeds"},
		{"provenance refused", func(_ *fakeGitHub, _ *service.UpdateConfig) {}, errors.New("no verified bundle"), "no verified bundle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGitHub(t, "v1.1.0", good)
			path := target(t)
			cfg := config(f, path, &fakeProvenance{err: tt.provenance})
			tt.arrange(f, &cfg)
			_, err := service.Update(context.Background(), cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one containing %q", err, tt.want)
			}
			if got := content(t, path); got != "old binary" {
				t.Errorf("binary = %q, want unchanged", got)
			}
			if names := entries(t, filepath.Dir(path)); len(names) != 1 {
				t.Errorf("directory = %v, want only the target", names)
			}
		})
	}
}

func TestRunProvenanceErrorIsWrapped(t *testing.T) {
	sentinel := errors.New("sentinel")
	f := newFakeGitHub(t, "v1.1.0", []byte("new"))
	_, err := service.Update(context.Background(), config(f, target(t), &fakeProvenance{err: sentinel}))
	if !errors.Is(err, sentinel) {
		t.Errorf("error = %v, want it to wrap the cause", err)
	}
}

func TestRunReleaseLookupFails(t *testing.T) {
	f := newFakeGitHub(t, "v1.1.0", []byte("new"))
	cfg := config(f, target(t), &fakeProvenance{})
	cfg.Requested = "v9.9.9"
	if _, err := service.Update(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("error = %v, want the status", err)
	}
}

func TestRunMissingTargetDirectory(t *testing.T) {
	f := newFakeGitHub(t, "v1.1.0", []byte("new"))
	path := filepath.Join(t.TempDir(), "missing", "action-runner-scaler")
	if _, err := service.Update(context.Background(), config(f, path, &fakeProvenance{})); err == nil {
		t.Error("missing directory accepted")
	}
}

func TestLimitDefaults(t *testing.T) {
	if service.DefaultMaxBinaryBytes != 200<<20 || service.DefaultMaxSumsBytes != 64<<10 {
		t.Errorf("limits = %d, %d", service.DefaultMaxBinaryBytes, service.DefaultMaxSumsBytes)
	}
}

func TestAssetName(t *testing.T) {
	if got := service.AssetName("darwin", "arm64"); got != "action-runner-scaler_darwin_arm64" {
		t.Errorf("AssetName = %q", got)
	}
}

func TestRestartCommands(t *testing.T) {
	got, err := service.RestartCommands("darwin", 501, "/Users/tim")
	want := [][]string{
		{"launchctl", "bootout", "gui/501/io.github.arcorbis.action-runner-scaler"},
		{"launchctl", "bootstrap", "gui/501", "/Users/tim/Library/LaunchAgents/io.github.arcorbis.action-runner-scaler.plist"},
	}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("darwin = %v %v, want %v", got, err, want)
	}
	got, err = service.RestartCommands("linux", 501, "/home/tim")
	want = [][]string{{"systemctl", "--user", "restart", "action-runner-scaler.service"}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("linux = %v %v, want %v", got, err, want)
	}
	if _, err = service.RestartCommands("windows", 0, "/"); err == nil {
		t.Error("windows accepted")
	}
}

func TestRestartChecks(t *testing.T) {
	got, err := service.RestartChecks("darwin", 501, "/Users/tim")
	want := [][]string{{"launchctl", "print", "gui/501/io.github.arcorbis.action-runner-scaler"}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("darwin = %v %v, want %v", got, err, want)
	}
	got, err = service.RestartChecks("linux", 1000, "/home/tim")
	want = [][]string{{"systemctl", "--user", "cat", "action-runner-scaler.service"}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("linux = %v %v, want %v", got, err, want)
	}
	if got, err = service.RestartChecks("linux", 0, "/root"); err != nil || len(got) != 1 {
		t.Errorf("linux root = %v %v, want the command", got, err)
	}
	if got, err = service.RestartChecks("darwin", 0, "/var/root"); err == nil || got != nil || !strings.Contains(err.Error(), "root") {
		t.Errorf("darwin root = %v %v, want a refusal", got, err)
	}
	if got, err = service.RestartChecks("windows", 501, "/"); err == nil || got != nil {
		t.Errorf("windows = %v %v, want an error", got, err)
	}
}

func TestCheckServiceFile(t *testing.T) {
	for _, tc := range []struct {
		goos string
		path func(home string) string
	}{
		{"darwin", launchd.Path},
		{"linux", systemd.Path},
	} {
		home := t.TempDir()
		if err := service.CheckServiceFile(tc.goos, home); err == nil {
			t.Errorf("%s: missing file accepted", tc.goos)
		}
		path := tc.path(home)
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := service.CheckServiceFile(tc.goos, home); err == nil {
			t.Errorf("%s: directory accepted", tc.goos)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := service.CheckServiceFile(tc.goos, home); err != nil {
			t.Errorf("%s: %v", tc.goos, err)
		}
		if os.Getuid() != 0 {
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			if err := service.CheckServiceFile(tc.goos, home); err == nil {
				t.Errorf("%s: unreadable file accepted", tc.goos)
			}
		}
	}
	if err := service.CheckServiceFile("windows", t.TempDir()); err == nil {
		t.Error("windows accepted")
	}
}

func TestServiceFilePath(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin": "/h/Library/LaunchAgents/io.github.arcorbis.action-runner-scaler.plist",
		"linux":  "/h/.config/systemd/user/action-runner-scaler.service",
	} {
		if got, err := service.ServiceFilePath(goos, "/h"); err != nil || got != want {
			t.Errorf("%s = %q %v, want %q", goos, got, err, want)
		}
	}
	if _, err := service.ServiceFilePath("windows", "/h"); err == nil {
		t.Error("windows accepted")
	}
}

func TestValidVersion(t *testing.T) {
	for _, ok := range []string{"", "v1.2.3", "v0.0.10"} {
		if err := service.ValidVersion(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"1.2.3", "latest", "v1.2", "v1.2.3-rc1"} {
		if err := service.ValidVersion(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
