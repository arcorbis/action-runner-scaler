package cli_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
	"github.com/arcorbis/action-runner-scaler/internal/tart/tarttest"
)

const (
	imageTart    = "/opt/invented/tart"
	imageName    = "invented-runner-macos"
	imageBase    = "registry.invented/base@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	copyingXcode = "/usr/bin/tar -C /opt/invented/Xcode.app -cf - . | " + imageTart + " exec -i " + imageName + "-candidate /bin/sh -c sudo -n rm -rf /Applications/Xcode.app && sudo -n mkdir /Applications/Xcode.app && sudo -n tar -C /Applications/Xcode.app -xpf -"
)

// recipeAPI answers as GitHub does for a repository that holds a recipe.
type recipeAPI struct {
	mu       sync.Mutex
	requests int
}

func (a *recipeAPI) RoundTrip(request *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.requests++
	a.mu.Unlock()
	status, body := http.StatusOK, `{"base_image":"`+imageBase+`","runner_version":"v2.0.0","runner_sha256":"`+strings.Repeat("a", 64)+`"}`
	switch {
	case request.Method == http.MethodPost:
		status, body = http.StatusCreated, `{"token":"canary-token"}`
	case request.URL.Path != "/repos/invented-org/infra/contents/recipe.json":
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

func (a *recipeAPI) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.requests
}

// keeperRun is a run whose macos class is a tart runtime over fake commands.
type keeperRun struct {
	h        *harness
	commands *tarttest.Commands
	api      *recipeAPI
	home     string
	path     string
}

func newKeeperRun(t *testing.T, keeper bool) keeperRun {
	t.Helper()
	r := keeperRun{
		h:        newHarness(),
		commands: &tarttest.Commands{Image: imageName, IP: "192.168.64.7", Outputs: map[string]string{}},
		api:      &recipeAPI{},
		home:     t.TempDir(),
	}
	r.commands.Outputs["/usr/bin/ssh-keygen -y -f /opt/invented/runner-key"] = "ssh-ed25519 AAAAinvented\n"
	r.h.deps.NewTart = func(config tart.Config, _ *slog.Logger, _ tart.Recorder) (runner.Runtime, error) {
		config.Commands = r.commands
		return tart.New(config)
	}
	r.h.deps.HTTPClient = &http.Client{Transport: r.api}
	r.h.deps.APIBase = "https://api.invented"
	r.h.deps.UserHomeDir = func() (string, error) { return r.home, nil }
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "key.pem")
	encoded := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(keyPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	r.path = writeConfig(t, keyPath, map[string]int{"small": 1}, "")
	macos := map[string]any{}
	for field, value := range macOSBackend {
		macos[field] = value
	}
	if keeper {
		macos["image_keeper"] = map[string]any{
			"xcode_path": "/opt/invented/Xcode.app", "recipe_repository": "invented-org/infra",
			"recipe_path": "recipe.json",
		}
	}
	setField(t, r.path, "macos", macos)
	return r
}

// start runs the scaler until the returned function ends it.
func (r keeperRun) start(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var stderr bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- cli.Run(ctx, []string{"run", "--config", r.path}, r.h.deps, &stderr) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v\n%s", err, stderr.String())
		}
	}
}

func (r keeperRun) state() string {
	content, _ := os.ReadFile(filepath.Join(r.home, ".local", "state", "action-runner-scaler", "macos-image.json"))
	return string(content)
}

func TestARunWithAnImageKeeperBuildsAndSwapsTheImage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newKeeperRun(t, true)
		defer r.start(t)()
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		rename := imageTart + " rename " + imageName + "-candidate " + imageName
		if !slices.Contains(r.commands.Calls(), rename) {
			t.Errorf("no swap in %q", r.commands.Calls())
		}
		if state := r.state(); !strings.Contains(state, `"base_image":"`+imageBase+`"`) {
			t.Errorf("state = %q, want the base image", state)
		}
	})
}

// An adopted runner is busy, whatever its class.
func TestABusyContainerRunnerHoldsTheBuildBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newKeeperRun(t, true)
		r.h.existing["small"] = []string{hostLabel + "-small-aaaaaaaa"}
		defer r.start(t)()
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := r.commands.Calls(); slices.Contains(got, imageTart+" clone "+imageBase+" "+imageName+"-candidate") {
			t.Errorf("a build started beside a busy runner: %q", got)
		}
		r.h.podman.ExitAll()
	})
}

// A host runs two macOS VMs at most, so a build leaves one place to the runners.
func TestABuildTakesOneOfTheTwoMacOSPlaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newKeeperRun(t, true)
		r.commands.Hang = map[string]bool{copyingXcode: true}
		building := make(chan struct{})
		r.h.behaviour[scaleSetIDs["macos"]] = assign(2, building)
		defer r.start(t)()
		time.Sleep(11 * time.Minute)
		close(building)
		synctest.Wait()
		runners := 0
		for _, call := range r.commands.Calls() {
			if strings.HasPrefix(call, imageTart+" clone "+imageName+" ") {
				runners++
			}
		}
		if runners != 1 {
			t.Errorf("runners started during a build = %d, want 1", runners)
		}
		for n := range r.commands.Starts() {
			r.commands.End(n, 0)
		}
	})
}

func TestARunWithoutAnImageKeeperLeavesTheImage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newKeeperRun(t, false)
		defer r.start(t)()
		time.Sleep(7 * time.Hour)
		synctest.Wait()
		if got := r.commands.Calls(); slices.ContainsFunc(got, func(call string) bool { return call != imageTart+" list --format json" }) {
			t.Errorf("calls = %q, want lists alone", got)
		}
		if got := r.api.count(); got != 0 {
			t.Errorf("requests = %d, want 0", got)
		}
		if state := r.state(); state != "" {
			t.Errorf("state = %q, want none", state)
		}
	})
}
