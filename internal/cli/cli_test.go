package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/google/uuid"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/github/githubtest"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/runner/runnertest"
	"github.com/arcorbis/action-runner-scaler/internal/scaler/scalertest"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

const (
	hostLabel     = "canary-host"
	tokenSentinel = "canary-bootstrap-token"
	jitSentinel   = "canary-jit-configuration"
	// keyBody is the base64 of "KEYSENTINEL".
	keyBody      = "S0VZU0VOVElORUw="
	keyPEM       = "-----BEGIN PRIVATE KEY-----\n" + keyBody + "\n-----END PRIVATE KEY-----\n"
	secretID     = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	fakeBwsName  = "bws-fake"
	organization = "https://github.com/invented-org"
	processID    = 4242
	runnerImage  = "registry.invented/runner:1.0.0@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// TestMain makes the test binary the fake bws when a symlink named fakeBwsName runs it, and the fake podman when
// its environment sets podmantest.Switch.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == fakeBwsName {
		out, _ := json.Marshal(map[string]string{"value": keyPEM})
		os.Stdout.Write(out)
		os.Exit(0)
	}
	podmantest.Main(m)
}

// fetchedKey runs the real credentials.FetchKey against the fake bws, outside any bubble.
func fetchedKey(t *testing.T, token credentials.Token) credentials.Key {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), fakeBwsName)
	if err := os.Symlink(binary, path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, err := credentials.FetchKey(ctx, path, token, secretID)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func writeToken(t *testing.T) string {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "home", "canary", "bootstrap")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "token")
	if err := os.WriteFile(path, []byte(tokenSentinel+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeConfig writes a configuration file with the given classes and an optional podman machine.
func writeConfig(t *testing.T, tokenPath string, classes map[string]int, machine string) string {
	t.Helper()
	podman := map[string]any{"path": "/opt/invented/podman", "environment": []string{"PATH=/invented"}}
	if machine != "" {
		podman["machine"] = machine
		podman["machine_idle_delay"] = "10m"
	}
	content, err := json.Marshal(map[string]any{
		"organization_url":     organization,
		"runner_group":         scaleset.DefaultRunnerGroup,
		"host":                 hostLabel,
		"architecture":         "ARM64",
		"image":                runnerImage,
		"classes":              classes,
		"github_app":           map[string]any{"client_id": "Iv1.invented", "installation_id": 7},
		"bitwarden":            map[string]any{"secret_id": secretID, "bws_path": "/opt/invented/bws"},
		"bootstrap_token_path": tokenPath,
		"podman":               podman,
		"runner_idle_delay":    "15m",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// scaleSetIDs gives each class a scale set ID.
var scaleSetIDs = map[runner.ClassName]int{"small": 11, "medium": 12, "large": 13, "macos": 14}

// macOSBackend is the macos object of a configuration that serves the macos class.
var macOSBackend = map[string]any{
	"max_runners":  2,
	"tart_path":    "/opt/invented/tart",
	"ssh_path":     "/opt/invented/ssh",
	"ssh_key_path": "/opt/invented/runner-key",
	"image":        "invented-runner-macos",
	"guest_user":   "runner",
	"boot_timeout": "2m",
}

// writeMacOSConfig writes the configuration of writeConfig with the macos object.
func writeMacOSConfig(t *testing.T, tokenPath string, classes map[string]int, machine string) string {
	t.Helper()
	path := writeConfig(t, tokenPath, classes, machine)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(content, &tree); err != nil {
		t.Fatal(err)
	}
	tree["macos"] = macOSBackend
	if content, err = json.Marshal(tree); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type fakeSession struct {
	scaleSetID int
	owner      string
	closes     *atomic.Int64
	closeError atomic.Value // context error at Close
	closedCtx  chan error
	closeErr   error
}

func (s *fakeSession) GetMessage(context.Context, int, int) (*scaleset.RunnerScaleSetMessage, error) {
	return nil, errors.New("unused")
}
func (s *fakeSession) DeleteMessage(context.Context, int) error { return nil }
func (s *fakeSession) AcquireJobs(context.Context, []int64) ([]int64, error) {
	return nil, nil
}
func (s *fakeSession) Session() scaleset.RunnerScaleSetSession {
	return scaleset.RunnerScaleSetSession{SessionID: uuid.New()}
}
func (s *fakeSession) Close(ctx context.Context) error {
	s.closedCtx <- ctx.Err()
	s.closes.Add(1)
	return s.closeErr
}

type fakeClient struct {
	githubtest.Runners
	mu       sync.Mutex
	config   scaleset.ClientWithGitHubAppConfig
	sessions map[int]*fakeSession
	closes   atomic.Int64
	// sessionError fails MessageSessionClient for that scale set ID.
	sessionError map[int]error
	// closeError fails the Close of every session.
	closeError error
	// created holds the scale sets created, in order.
	created []scaleset.RunnerScaleSet
	// stale is a scale set GitHub already holds, whose labels an update keeps.
	stale *scaleset.RunnerScaleSet
	// deleted holds the IDs of the scale sets deleted, in order.
	deleted []int
}

func (c *fakeClient) GetRunnerGroupByName(context.Context, string) (*scaleset.RunnerGroup, error) {
	return nil, errors.New("unused")
}
func (c *fakeClient) GetRunnerScaleSet(_ context.Context, _ int, name string) (*scaleset.RunnerScaleSet, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stale != nil && c.stale.Name == name {
		return c.stale, nil
	}
	return nil, nil
}
func (c *fakeClient) CreateRunnerScaleSet(_ context.Context, set *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	c.mu.Lock()
	c.created = append(c.created, *set)
	c.mu.Unlock()
	name := strings.TrimPrefix(set.Name, "canary-host-")
	return &scaleset.RunnerScaleSet{ID: scaleSetIDs[runner.ClassName(name)], Name: set.Name, Labels: set.Labels}, nil
}
func (c *fakeClient) UpdateRunnerScaleSet(context.Context, int, *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stale == nil {
		return nil, errors.New("unused")
	}
	return c.stale, nil
}
func (c *fakeClient) DeleteRunnerScaleSet(_ context.Context, id int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleted = append(c.deleted, id)
	c.stale = nil
	return nil
}
func (c *fakeClient) MessageSessionClient(_ context.Context, id int, owner string) (github.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.sessionError[id]; err != nil {
		return nil, err
	}
	s := &fakeSession{scaleSetID: id, owner: owner, closes: &c.closes, closedCtx: make(chan error, 4), closeErr: c.closeError}
	c.sessions[id] = s
	return s, nil
}

// labelsOf returns the label names of each scale set created, by name.
func (c *fakeClient) labelsOf() map[string][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	labels := map[string][]string{}
	for _, set := range c.created {
		for _, label := range set.Labels {
			labels[set.Name] = append(labels[set.Name], label.Name)
		}
	}
	return labels
}

func newFakeClient() *fakeClient {
	return &fakeClient{Runners: githubtest.Runners{JIT: jitSentinel}, sessions: map[int]*fakeSession{}, sessionError: map[int]error{}}
}

type fakeListener struct {
	config listener.Config
	run    func(ctx context.Context, scaler listener.Scaler) error
}

func (l *fakeListener) Run(ctx context.Context, scaler listener.Scaler) error {
	return l.run(ctx, scaler)
}

// fakePodman is the podman of a run: a runtime that runs nothing, podman commands whose machine runs, and a repair that records its image.
type fakePodman struct {
	*runnertest.Runtime
	*podmantest.Commands
	*scalertest.Repairer
	path string
	env  []string
}

// newFakePodman returns a fake whose List returns the containers of existing for each class.
func newFakePodman(existing map[runner.ClassName][]string) *fakePodman {
	return &fakePodman{
		Runtime: &runnertest.Runtime{
			OnList: func(class runner.ClassName) ([]string, error) { return existing[class], nil },
		},
		Commands: &podmantest.Commands{State: podmantest.Running},
		Repairer: &scalertest.Repairer{},
	}
}

// harness holds the fakes of one run and the Dependencies built on them.
type harness struct {
	client *fakeClient
	podman *fakePodman
	// tart is the runtime of the macos class; tartConfigs holds the configuration of each NewTart call.
	tart        *runnertest.Runtime
	tartConfigs []tart.Config
	existing    map[runner.ClassName][]string
	listeners   map[int]*fakeListener
	// behaviour is the Run of the listener of a scale set ID. Default: wait for the context.
	behaviour map[int]func(ctx context.Context, scaler listener.Scaler) error
	// environment holds the variables that LookupEnv reads.
	environment map[string]string
	token       string
	key         credentials.Key
	fetchErr    error
	fetchCall   atomic.Int64
	clientNew   atomic.Int64
	// jwtNew counts the clients built with a JWT provider; jwtConfig and jwtProvider hold the last call.
	jwtNew      atomic.Int64
	jwtConfig   scaleset.ClientWithJWTProviderConfig
	jwtProvider scaleset.JWTProvider
	mu          sync.Mutex
	deps        cli.Dependencies
	stdout      bytes.Buffer
}

func newHarness(key credentials.Key) *harness {
	existing := map[runner.ClassName][]string{}
	h := &harness{
		client:    newFakeClient(),
		podman:    newFakePodman(existing),
		tart:      &runnertest.Runtime{},
		existing:  existing,
		listeners: map[int]*fakeListener{},
		behaviour: map[int]func(context.Context, listener.Scaler) error{},
		key:       key,
	}
	h.deps = cli.Dependencies{
		NewClient: func(config scaleset.ClientWithGitHubAppConfig) (github.Client, error) {
			h.clientNew.Add(1)
			h.client.config = config
			return h.client, nil
		},
		NewClientWithJWTProvider: func(config scaleset.ClientWithJWTProviderConfig, provider scaleset.JWTProvider) (github.Client, error) {
			h.jwtNew.Add(1)
			h.jwtConfig, h.jwtProvider = config, provider
			return h.client, nil
		},
		NewListener: func(session github.Session, config listener.Config) (github.Listener, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			run := h.behaviour[config.ScaleSetID]
			if run == nil {
				run = func(ctx context.Context, _ listener.Scaler) error {
					<-ctx.Done()
					return ctx.Err()
				}
			}
			l := &fakeListener{config: config, run: run}
			h.listeners[config.ScaleSetID] = l
			return l, nil
		},
		NewPodman: func(path string, environment []string, _ *slog.Logger, _ podman.Recorder) (cli.Podman, error) {
			h.podman.path, h.podman.env = path, environment
			return h.podman, nil
		},
		NewTart: func(config tart.Config, _ *slog.Logger, _ tart.Recorder) (runner.Runtime, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.tartConfigs = append(h.tartConfigs, config)
			return h.tart, nil
		},
		FetchKey: func(_ context.Context, _ string, token credentials.Token, _ string) (credentials.Key, error) {
			h.fetchCall.Add(1)
			h.token = token.Reveal()
			return h.key, h.fetchErr
		},
		LoadToken:   credentials.LoadToken,
		ReadKeyFile: credentials.ReadKeyFile,
		LookupEnv: func(name string) (string, bool) {
			value, ok := h.environment[name]
			return value, ok
		},
		Getpid:  func() int { return processID },
		Version: "1.2.3",
		Stdout:  &h.stdout,
	}
	return h
}

func (h *harness) listener(id int) *fakeListener {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listeners[id]
}

func TestTwoClasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		h.existing["small"] = []string{"canary-host-small-aaaaaaaa"}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 2, "medium": 3}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()

		if l := h.listener(11); l == nil || l.config.MaxRunners != 2 || l.config.ScaleSetID != 11 {
			t.Errorf("small listener = %+v, want scale set 11 with maximum 2", l)
		}
		if l := h.listener(12); l == nil || l.config.MaxRunners != 3 || l.config.ScaleSetID != 12 {
			t.Errorf("medium listener = %+v, want scale set 12 with maximum 3", l)
		}
		if h.listener(13) != nil {
			t.Error("a listener runs for a class the host does not serve")
		}
		for id, session := range h.client.sessions {
			if session.owner != "canary-host" {
				t.Errorf("session of scale set %d has owner %q, want the host", id, session.owner)
			}
		}
		if got := h.client.config.GitHubConfigURL; got != organization {
			t.Errorf("client URL = %q, want %q", got, organization)
		}
		if got := h.client.config.GitHubAppAuth; got.ClientID != "Iv1.invented" || got.InstallationID != 7 {
			t.Errorf("client app = %+v", got)
		}
		if h.token != tokenSentinel {
			t.Error("FetchKey did not receive the bootstrap token")
		}
		if h.podman.path != "/opt/invented/podman" || !slices.Equal(h.podman.env, []string{"PATH=/invented"}) {
			t.Errorf("podman built with %q %q", h.podman.path, h.podman.env)
		}
		if waited := h.podman.Waited(); !slices.Equal(waited, []string{"canary-host-small-aaaaaaaa"}) {
			t.Errorf("adopted %q, want the container of the previous run", waited)
		}
		listed := h.podman.Listed()
		slices.Sort(listed)
		if !slices.Equal(listed, []runner.ClassName{"medium", "small"}) {
			t.Errorf("listed classes %q, want both", listed)
		}
		if calls := h.podman.Calls(); len(calls) != 0 {
			t.Errorf("podman Output called %q without a machine", calls)
		}
		if labels := h.client.labelsOf(); len(labels) != 2 || labels["canary-host-macos"] != nil {
			t.Errorf("scale sets created %v, want small and medium only", labels)
		}
		if len(h.tartConfigs) != 0 || h.listener(14) != nil {
			t.Errorf("a tart runtime or a macos listener runs without the macos object: %v", h.tartConfigs)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		h.podman.ExitAll()
	})
}

func TestTheMacOSObjectServesTheMacOSScaleSetWithTheTartRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		path := writeMacOSConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()

		labels := h.client.labelsOf()
		if want := []string{"self-hosted", "macOS", "ARM64", "medium"}; !slices.Equal(labels["canary-host-macos"], want) {
			t.Errorf("labels of the macos scale set = %q, want %q", labels["canary-host-macos"], want)
		}
		if want := []string{"self-hosted", "Linux", "ARM64", "small"}; !slices.Equal(labels["canary-host-small"], want) {
			t.Errorf("labels of the small scale set = %q, want %q", labels["canary-host-small"], want)
		}
		if l := h.listener(14); l == nil || l.config.MaxRunners != 2 {
			t.Errorf("macos listener = %+v, want scale set 14 with maximum 2", l)
		}
		if l := h.listener(11); l == nil || l.config.MaxRunners != 1 {
			t.Errorf("small listener = %+v, want scale set 11 with maximum 1", l)
		}
		want := []tart.Config{{
			TartPath: "/opt/invented/tart", SSHPath: "/opt/invented/ssh", Image: "invented-runner-macos", GuestUser: "runner",
			SSHKeyPath: "/opt/invented/runner-key", Host: hostLabel, BootTimeout: 2 * time.Minute,
		}}
		if !slices.Equal(h.tartConfigs, want) {
			t.Errorf("tart built with %+v, want %+v", h.tartConfigs, want)
		}
		if listed := h.tart.Listed(); !slices.Equal(listed, []runner.ClassName{"macos"}) {
			t.Errorf("tart listed %q, want the macos class only", listed)
		}
		if listed := h.podman.Listed(); !slices.Equal(listed, []runner.ClassName{"small"}) {
			t.Errorf("podman listed %q, want the small class only", listed)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		started := linesWithEvent(logLines(t, stderr.String()), "scaler.started")
		if len(started) != 1 || !maps.Equal(attributesOf(started[0]), map[string]any{"runner.class.count": float64(2)}) {
			t.Errorf("scaler.started lines = %v, want one with runner.class.count 2", started)
		}
	})
}

func TestAPauseOfTheMacOSClassRepairsNoContainerStorage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		again := make(chan struct{})
		h.behaviour[14] = func(ctx context.Context, scaler listener.Scaler) error {
			message := &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 2}}
			for range 2 {
				if err := scaler.Scale(ctx, message); err != nil {
					return err
				}
				<-again
			}
			<-ctx.Done()
			return ctx.Err()
		}
		path := writeMacOSConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()
		// Four VMs exit before they take a job: the macos class pauses.
		for range 2 {
			h.tart.ExitAll()
			synctest.Wait()
			again <- struct{}{}
			synctest.Wait()
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := len(h.tart.Requests()); got != 4 {
			t.Fatalf("%d VMs ran, want 4: the test proves nothing", got)
		}
		paused := linesWithEvent(logLines(t, stderr.String()), "runner.class.paused")
		if len(paused) == 0 || attributesOf(paused[0])["runner.class"] != "macos" {
			t.Fatalf("runner.class.paused lines = %v, want one for the macos class", paused)
		}
		if classes, images := h.podman.Classes(), h.podman.Images(); len(classes) != 0 || len(images) != 0 {
			t.Errorf("container storage repaired for %q with %q, want no repair", classes, images)
		}
	})
}

func TestMachineWrapsTheRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "invented-machine")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &bytes.Buffer{}) }()
		synctest.Wait()
		if calls := h.podman.Calls(); !slices.Contains(calls, "machine inspect --format {{.State}} invented-machine") {
			t.Errorf("the machine was not inspected: %q", calls)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v", err)
		}
		h.podman.ExitAll()
	})
}

func TestOneListenerFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		boom := errors.New("invented listener failure")
		h.behaviour[12] = func(context.Context, listener.Scaler) error { return boom }
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1, "large": 1}, "")
		err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
		if !errors.Is(err, boom) {
			t.Fatalf("Run = %v, want the listener error", err)
		}
		if !strings.Contains(err.Error(), `"medium"`) {
			t.Errorf("error %q does not name the class", err)
		}
		if strings.Contains(err.Error(), `"small"`) || strings.Contains(err.Error(), `"large"`) {
			t.Errorf("error %q names a class that did not fail", err)
		}
		if got := h.client.closes.Load(); got != 3 {
			t.Errorf("%d sessions closed, want 3", got)
		}
		h.podman.ExitAll()
	})
}

func TestFirstErrorIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		first := errors.New("invented first failure")
		h.behaviour[11] = func(context.Context, listener.Scaler) error { return first }
		// The second class fails after the first cancelled it, with an error of its own.
		h.behaviour[12] = func(ctx context.Context, _ listener.Scaler) error {
			<-ctx.Done()
			return errors.New("invented second failure")
		}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
		if !errors.Is(err, first) || !strings.Contains(err.Error(), `"small"`) {
			t.Fatalf("Run = %v, want the first failure of small", err)
		}
		h.podman.ExitAll()
	})
}

func TestSessionFailureNamesTheClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		boom := errors.New("invented session failure")
		h.client.sessionError[11] = boom
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), `"small"`) {
			t.Fatalf("Run = %v, want the session error of small", err)
		}
		if got := h.client.closes.Load(); got != 1 {
			t.Errorf("%d sessions closed, want the one opened", got)
		}
		h.podman.ExitAll()
	})
}

func TestCancelStopsEveryClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &bytes.Buffer{}) }()
		synctest.Wait()
		if got := h.client.closes.Load(); got != 0 {
			t.Fatalf("%d sessions closed before the cancel", got)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if got := h.client.closes.Load(); got != 2 {
			t.Errorf("%d sessions closed, want 2", got)
		}
		for id, session := range h.client.sessions {
			if err := <-session.closedCtx; err != nil {
				t.Errorf("session %d closed with a context that ended: %v", id, err)
			}
		}
		h.podman.ExitAll()
	})
}

func TestAdoptFailureNamesTheClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		h.podman.OnList = func(runner.ClassName) ([]string, error) {
			return nil, errors.New("invented list failure")
		}
		ran := false
		h.behaviour[11] = func(context.Context, listener.Scaler) error { ran = true; return nil }
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), `"small"`) || !strings.Contains(err.Error(), "invented list failure") {
			t.Fatalf("Run = %v, want the adopt error of small", err)
		}
		if ran {
			t.Error("the listener ran after a failed adoption")
		}
		h.podman.ExitAll()
	})
}

func TestEarlyFailuresPrecedeGitHub(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, h *harness) []string
		want  string
	}{
		{"missing bootstrap file", func(t *testing.T, h *harness) []string {
			missing := filepath.Join(t.TempDir(), "absent")
			return []string{"run", "--config", writeConfig(t, missing, map[string]int{"small": 1}, "")}
		}, "bootstrap file"},
		{"bws failure", func(t *testing.T, h *harness) []string {
			h.fetchErr = errors.New("invented bws failure")
			return []string{"run", "--config", writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")}
		}, "invented bws failure"},
		{"missing configuration", func(t *testing.T, h *harness) []string {
			return []string{"run", "--config", filepath.Join(t.TempDir(), "absent.json")}
		}, "configuration"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(credentials.Key{})
			arguments := c.setup(t, h)
			// The bound fails a run that wrongly goes on to serve, instead of hanging.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			err := cli.Run(ctx, arguments, h.deps, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Run = %v, want an error with %q", err, c.want)
			}
			if h.clientNew.Load() != 0 || len(h.client.sessions) != 0 {
				t.Error("GitHub was reached")
			}
		})
	}
}

func TestClientFailure(t *testing.T) {
	h := newHarness(credentials.Key{})
	h.deps.NewClient = func(scaleset.ClientWithGitHubAppConfig) (github.Client, error) {
		return nil, errors.New("invented client failure")
	}
	path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
	err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "invented client failure") {
		t.Fatalf("Run = %v", err)
	}
}

// writeKeyFileConfig writes the configuration of writeConfig with key_file in place of bitwarden and the token.
func writeKeyFileConfig(t *testing.T, keyPath string) string {
	t.Helper()
	path := writeConfig(t, "", map[string]int{"small": 1}, "")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(content, &tree); err != nil {
		t.Fatal(err)
	}
	delete(tree, "bitwarden")
	delete(tree, "bootstrap_token_path")
	tree["key_file"] = keyPath
	if content, err = json.Marshal(tree); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeKey(t *testing.T, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app-key.pem")
	if err := os.WriteFile(path, []byte(keyPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// noBitwarden fails the test when the run reaches the token or bws.
func noBitwarden(t *testing.T, h *harness) {
	t.Helper()
	h.deps.LoadToken = func(string) (credentials.Token, error) {
		t.Error("the run loaded the bootstrap token")
		return credentials.Token{}, errors.New("unexpected")
	}
}

func TestRunWithKeyFileBuildsTheClientWithAJWTProviderAndNeverStartsBws(t *testing.T) {
	h := newHarness(credentials.Key{})
	noBitwarden(t, h)
	h.deps.NewClientWithJWTProvider = func(config scaleset.ClientWithJWTProviderConfig, provider scaleset.JWTProvider) (github.Client, error) {
		h.jwtNew.Add(1)
		h.jwtConfig, h.jwtProvider = config, provider
		return nil, errors.New("invented client failure")
	}
	path := writeKeyFileConfig(t, writeKey(t, 0o600))
	err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "invented client failure") {
		t.Fatalf("Run = %v", err)
	}
	if h.jwtNew.Load() != 1 || h.clientNew.Load() != 0 {
		t.Errorf("NewClientWithJWTProvider called %d times and NewClient %d times, want 1 and 0", h.jwtNew.Load(), h.clientNew.Load())
	}
	if h.jwtProvider == nil {
		t.Error("the client received no JWT provider")
	}
	if h.jwtConfig.InstallationID == 0 || h.jwtConfig.GitHubConfigURL == "" || h.jwtConfig.SystemInfo.System != "action-runner-scaler" {
		t.Errorf("the client received the configuration %+v", h.jwtConfig)
	}
	if h.fetchCall.Load() != 0 {
		t.Error("the run started bws")
	}
}

func TestRunWithBitwardenBuildsTheClientWithTheKey(t *testing.T) {
	h := newHarness(credentials.Key{})
	h.deps.NewClient = func(config scaleset.ClientWithGitHubAppConfig) (github.Client, error) {
		h.clientNew.Add(1)
		return nil, errors.New("invented client failure")
	}
	path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
	if err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{}); err == nil {
		t.Fatal("Run succeeded")
	}
	if h.clientNew.Load() != 1 || h.jwtNew.Load() != 0 {
		t.Errorf("NewClient called %d times and NewClientWithJWTProvider %d times, want 1 and 0", h.clientNew.Load(), h.jwtNew.Load())
	}
}

func TestRunWithAKeyFileOpenToOthersStopsBeforeGitHub(t *testing.T) {
	h := newHarness(credentials.Key{})
	noBitwarden(t, h)
	keyPath := writeKey(t, 0o644)
	path := writeKeyFileConfig(t, keyPath)
	err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), keyPath) || strings.Contains(err.Error(), keyBody) {
		t.Fatalf("Run = %v, want an error naming the file without its content", err)
	}
	if h.clientNew.Load() != 0 || h.fetchCall.Load() != 0 {
		t.Error("the run reached GitHub or bws")
	}
}

func TestLogsHoldNoSecret(t *testing.T) {
	token, err := credentials.LoadToken(writeToken(t))
	if err != nil {
		t.Fatal(err)
	}
	key := fetchedKey(t, token)
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(key)
		// A job is assigned: the scaler asks the client for a JIT configuration and starts a runner with it.
		h.behaviour[11] = func(ctx context.Context, scaler listener.Scaler) error {
			message := &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 1}}
			if err := scaler.Scale(ctx, message); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		h.podman.ExitAll()
		synctest.Wait()

		if h.client.config.GitHubAppAuth.PrivateKey != keyPEM {
			t.Fatal("the client did not receive the key: the test proves nothing")
		}
		if started := h.podman.Requests(); len(started) != 1 || started[0].JITConfig != jitSentinel {
			t.Fatal("no runner started with the JIT configuration: the test proves nothing")
		}
		logs := stderr.String()
		started := linesWithEvent(logLines(t, logs), "runner.started")
		if len(started) != 1 {
			t.Fatalf("%d runner.started lines, want 1: %q", len(started), logs)
		}
		if got, want := attributesOf(started[0])["runner.id"], runner.ID(h.podman.Requests()[0].Name); got != want {
			t.Errorf("runner.id = %v, want %q, the suffix of the name the runtime received", got, want)
		}
		if strings.Contains(logs, "canary-host") {
			t.Errorf("logs hold the host label: %q", logs)
		}
		for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
			if !json.Valid([]byte(line)) {
				t.Errorf("log line is not JSON: %q", line)
			}
		}
		for _, secret := range []string{tokenSentinel, keyBody, "KEYSENTINEL", jitSentinel} {
			if strings.Contains(logs, secret) {
				t.Errorf("logs hold %q", secret)
			}
		}
	})
}

func TestAClassIssuesTheConfigurationsOfItsScaleSetAndRepairsItsStorage(t *testing.T) {
	token, err := credentials.LoadToken(writeToken(t))
	if err != nil {
		t.Fatal(err)
	}
	key := fetchedKey(t, token)
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(key)
		h.behaviour[12] = func(ctx context.Context, scaler listener.Scaler) error {
			message := &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 3}}
			if err := scaler.Scale(ctx, message); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
		path := writeConfig(t, writeToken(t), map[string]int{"medium": 3}, "")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &bytes.Buffer{}) }()
		synctest.Wait()
		// Three runners exit before they take a job: the class pauses and its storage is repaired.
		h.podman.ExitAll()
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		if got := h.client.ScaleSetIDs(); !slices.Equal(got, []int{12, 12, 12}) {
			t.Errorf("JIT configuration scale set IDs = %v, want [12 12 12]", got)
		}
		if got := h.podman.Images(); !slices.Equal(got, []string{runnerImage}) {
			t.Errorf("repaired images = %q, want [%s]", got, runnerImage)
		}
		if got := h.podman.Classes(); !slices.Equal(got, []runner.ClassName{"medium"}) {
			t.Errorf("repaired classes = %q, want [medium]", got)
		}
	})
}

// logLines decodes each line of a run's log. An empty log has no line.
func logLines(t *testing.T, logs string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for text := range strings.Lines(logs) {
		var line map[string]any
		if err := json.Unmarshal([]byte(text), &line); err != nil {
			t.Fatalf("log line %q is not JSON: %v", text, err)
		}
		lines = append(lines, line)
	}
	return lines
}

// linesWithEvent returns the lines of the event, in order.
func linesWithEvent(lines []map[string]any, event string) []map[string]any {
	var found []map[string]any
	for _, line := range lines {
		if line["event_name"] == event {
			found = append(found, line)
		}
	}
	return found
}

// attributesOf returns the attributes of a line.
func attributesOf(line map[string]any) map[string]any {
	attributes, _ := line["attributes"].(map[string]any)
	return attributes
}

// lineWithBody returns the first line whose body is body.
func lineWithBody(t *testing.T, lines []map[string]any, body string) map[string]any {
	t.Helper()
	for _, line := range lines {
		if line["body"] == body {
			return line
		}
	}
	t.Fatalf("no line with the body %q in %v", body, lines)
	return nil
}

func TestRunWritesTheLogDataModelForItsOwnLinesAndTheListeners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		h.environment = map[string]string{"OTEL_RESOURCE_ATTRIBUTES": "deployment.environment.name=development"}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()
		l := h.listener(11)
		if l == nil {
			t.Fatal("no listener for the small class")
		}
		l.config.Logger.Info("message received", slog.Int("lastMessageID", 5))
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		lines := logLines(t, stderr.String())
		servings := linesWithEvent(lines, "scaleset.serving")
		if len(servings) != 1 {
			t.Fatalf("%d scaleset.serving lines, want 1", len(servings))
		}
		serving := servings[0]
		if serving["severity_text"] != "INFO" || serving["severity_number"] != float64(9) {
			t.Errorf("severity = %v %v, want INFO 9", serving["severity_text"], serving["severity_number"])
		}
		wantServing := map[string]any{"runner.class": "small", "runner.scale_set.id": float64(11), "runner.scale_set.labels": "self-hosted,Linux,ARM64,small", "runner.scale_set.max_runners": float64(1)}
		if got := attributesOf(serving); !maps.Equal(got, wantServing) {
			t.Errorf("scaleset.serving attributes = %v, want %v", got, wantServing)
		}
		resource, _ := serving["resource"].(map[string]any)
		want := map[string]any{"service.name": "action-runner-scaler", "service.version": "1.2.3", "deployment.environment.name": "development", "process.pid": float64(processID)}
		for key, value := range want {
			if resource[key] != value {
				t.Errorf("resource %s = %v, want %v", key, resource[key], value)
			}
		}
		message := lineWithBody(t, lines, "message received")
		if message["event_name"] != "listener.message" {
			t.Errorf("listener event_name = %v, want listener.message", message["event_name"])
		}
		if attributes, _ := message["attributes"].(map[string]any); attributes["listener.lastMessageID"] != float64(5) {
			t.Errorf("listener attributes = %v, want listener.lastMessageID 5", message["attributes"])
		}
	})
}

func TestRunWarnsOfAScaleSetCreatedAgainAndNamesItsLabels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		h.client.stale = &scaleset.RunnerScaleSet{ID: 7, Name: "canary-host-small", Labels: []scaleset.Label{{Type: "System", Name: "small"}, {Type: "System", Name: "linux"}}}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()
		l := h.listener(11)
		if l == nil {
			t.Fatal("no listener for the small class")
		}
		l.config.Logger.Info("message received")
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		if !slices.Equal(h.client.deleted, []int{7}) {
			t.Errorf("deleted %v, want the stale scale set 7", h.client.deleted)
		}
		lines := logLines(t, stderr.String())
		replaced := linesWithEvent(lines, "scaleset.replaced")
		if len(replaced) != 1 || replaced[0]["severity_text"] != "WARN" {
			t.Fatalf("scaleset.replaced lines = %v, want one WARN", replaced)
		}
		want := map[string]any{"runner.class": "small", "runner.scale_set.id": float64(11), "runner.scale_set.labels": "self-hosted,Linux,ARM64,small", "runner.scale_set.replaced_labels": "small,linux"}
		got := attributesOf(replaced[0])
		for key, value := range want {
			if got[key] != value {
				t.Errorf("scaleset.replaced %s = %v, want %v", key, got[key], value)
			}
		}
		message := lineWithBody(t, lines, "message received")
		if got := attributesOf(message); got["runner.scale_set.id"] != float64(11) || got["runner.class"] != "small" {
			t.Errorf("listener attributes = %v, want the class small and the scale set 11", got)
		}
		loggingtest.CheckLines(t, stderr.String(), "canary-host")
	})
}

func TestRunLogsItsStartWithTheClassCountAndItsStopOnACancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		lines := logLines(t, stderr.String())
		started := linesWithEvent(lines, "scaler.started")
		if len(started) != 1 || started[0]["severity_text"] != "INFO" || !maps.Equal(attributesOf(started[0]), map[string]any{"runner.class.count": float64(2)}) {
			t.Errorf("scaler.started lines = %v, want one INFO line with runner.class.count 2", started)
		}
		stopped := linesWithEvent(lines, "scaler.stopped")
		if len(stopped) != 1 || stopped[0]["severity_text"] != "INFO" || stopped[0]["attributes"] != nil {
			t.Errorf("scaler.stopped lines = %v, want one INFO line with no attribute", stopped)
		}
		if lines[len(lines)-1]["event_name"] != "scaler.stopped" {
			t.Errorf("last line = %v, want scaler.stopped", lines[len(lines)-1])
		}
	})
}

func TestAFailedRunWritesNoStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		h.client.sessionError[11] = errors.New("invented session failure")
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		var stderr bytes.Buffer
		if err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &stderr); err == nil {
			t.Fatal("Run = nil, want the session error")
		}
		if got := linesWithEvent(logLines(t, stderr.String()), "scaler.stopped"); len(got) != 0 {
			t.Errorf("a failed run wrote %v", got)
		}
	})
}

func TestASessionCloseFailureIsLoggedWithTheClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(credentials.Key{})
		h.client.closeError = errors.New("invented close failure")
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		failed := linesWithEvent(logLines(t, stderr.String()), "session.close.failed")
		if len(failed) != 1 {
			t.Fatalf("%d session.close.failed lines, want 1: %s", len(failed), stderr.String())
		}
		attributes := attributesOf(failed[0])
		if failed[0]["severity_text"] != "ERROR" || attributes["runner.class"] != "small" || attributes["error.type"] != "*errors.errorString" {
			t.Errorf("session.close.failed = %v, want ERROR with the class and the error type", failed[0])
		}
		if strings.Contains(stderr.String(), "invented close failure") {
			t.Errorf("the log holds the error message: %s", stderr.String())
		}
	})
}

func TestAMalformedResourceAttributeStopsTheRunBeforeGitHub(t *testing.T) {
	h := newHarness(credentials.Key{})
	h.environment = map[string]string{"OTEL_RESOURCE_ATTRIBUTES": "novalue"}
	path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
	err := cli.Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "OTEL_RESOURCE_ATTRIBUTES") {
		t.Fatalf("Run = %v, want an error naming OTEL_RESOURCE_ATTRIBUTES", err)
	}
	if h.clientNew.Load() != 0 || h.fetchCall.Load() != 0 {
		t.Fatal("the run reached Bitwarden or GitHub before it refused the variable")
	}
}

func TestAFailedRunWritesOneFatalLineAndNothingAfterIt(t *testing.T) {
	h := newHarness(credentials.Key{})
	missing := filepath.Join(t.TempDir(), "absent.json")
	var stderr bytes.Buffer
	if code := cli.Main(context.Background(), []string{"run", "--config", missing}, h.deps, &stderr); code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	lines := logLines(t, stderr.String())
	if len(lines) != 1 {
		t.Fatalf("%d lines on stderr, want 1: %s", len(lines), stderr.String())
	}
	attributes := attributesOf(lines[0])
	if lines[0]["severity_text"] != "FATAL" || lines[0]["event_name"] != "scaler.failed" {
		t.Errorf("line = %v, want FATAL scaler.failed", lines[0])
	}
	if attributes["code.function.name"] == nil || attributes["error.type"] == nil || attributes["exception.stacktrace"] == nil {
		t.Errorf("attributes = %v, want the code location and the error", attributes)
	}
	if strings.Contains(stderr.String(), missing) {
		t.Errorf("the line holds the path of the configuration: %s", stderr.String())
	}
}

func TestAFailedCommandOtherThanRunPrintsItsErrorInPlainText(t *testing.T) {
	h := newHarness(credentials.Key{})
	var stderr bytes.Buffer
	if code := cli.Main(context.Background(), []string{"version", "extra"}, h.deps, &stderr); code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	if got := stderr.String(); !strings.HasPrefix(got, "action-runner-scaler: ") || !strings.Contains(got, `"extra"`) || json.Valid([]byte(got)) {
		t.Errorf("stderr = %q, want the error in plain text", got)
	}
}

func TestMainReturnsZeroAfterASuccess(t *testing.T) {
	h := newHarness(credentials.Key{})
	var stderr bytes.Buffer
	if code := cli.Main(context.Background(), []string{"version"}, h.deps, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit code %d and stderr %q, want 0 and nothing", code, stderr.String())
	}
}

// checkPanicked checks that a child wrote one scaler.panicked line naming the function, and exited with 2.
func checkPanicked(t *testing.T, exit loggingtest.Exit, function string) {
	t.Helper()
	if exit.Code != 2 {
		t.Fatalf("exit code %d, want 2: %s", exit.Code, exit.Stderr)
	}
	panicked := linesWithEvent(logLines(t, exit.Stderr), "scaler.panicked")
	if len(panicked) != 1 || panicked[0]["severity_text"] != "FATAL" {
		t.Fatalf("scaler.panicked lines = %v, want one FATAL line", panicked)
	}
	if trace, _ := attributesOf(panicked[0])["exception.stacktrace"].(string); !strings.Contains(trace, function) {
		t.Errorf("the trace lacks %s: %s", function, trace)
	}
}

func TestAPanicInAClassWritesScalerPanickedAndExitsWithTwo(t *testing.T) {
	if loggingtest.IsChild(t) {
		h := newHarness(credentials.Key{})
		h.behaviour[11] = func(context.Context, listener.Scaler) error { panic("invented class panic") }
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		os.Exit(cli.Main(context.Background(), []string{"run", "--config", path}, h.deps, os.Stderr))
	}
	checkPanicked(t, loggingtest.RunChild(t), "cli_test.TestAPanicInAClassWritesScalerPanickedAndExitsWithTwo.func1()")
}

func TestAPanicInTheRunWritesScalerPanickedAndExitsWithTwo(t *testing.T) {
	if loggingtest.IsChild(t) {
		h := newHarness(credentials.Key{})
		h.deps.LoadToken = func(string) (credentials.Token, error) { panic("invented run panic") }
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		os.Exit(cli.Main(context.Background(), []string{"run", "--config", path}, h.deps, os.Stderr))
	}
	checkPanicked(t, loggingtest.RunChild(t), "cli_test.TestAPanicInTheRunWritesScalerPanickedAndExitsWithTwo.func1()")
}

// fakeTartScript lists one VM of the macos class whose suffix is the last element of HOME, then the value of
// CANARY_VARIABLE or none. It uses shell built-ins only, so that it runs without PATH.
const fakeTartScript = `#!/bin/sh
printf '[{"Name":"canary-host-macos-%s-%s"}]' "${HOME##*/}" "${CANARY_VARIABLE:-none}"
`

func TestTheDefaultTartRunsItsProgramsWithTheHomeDirectoryAlone(t *testing.T) {
	directory := t.TempDir()
	program := filepath.Join(directory, "tart")
	if err := os.WriteFile(program, []byte(fakeTartScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(directory, "canaryhome"))
	t.Setenv("CANARY_VARIABLE", "inherited")
	logger := slog.New(slog.DiscardHandler)
	registry := metrics.New(metrics.Config{})
	runtime, err := cli.DefaultDependencies().NewTart(tart.Config{
		TartPath: program, SSHPath: "/opt/invented/ssh", Image: "invented-runner-macos", GuestUser: "runner",
		SSHKeyPath: "/opt/invented/runner-key", Host: hostLabel, BootTimeout: 2 * time.Minute,
	}, logger, registry)
	if err != nil {
		t.Fatalf("NewTart: %v", err)
	}
	if vms, ok := runtime.(*tart.Runtime); !ok || vms.Logger != logger || vms.Metrics != tart.Recorder(registry) {
		t.Errorf("NewTart = %T, want a tart runtime that logs to the run's logger and counts on its registry", runtime)
	}
	names, err := runtime.List(context.Background(), "macos")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if want := []string{"canary-host-macos-canaryhome-none"}; !slices.Equal(names, want) {
		t.Errorf("List = %q, want %q: tart runs with HOME and nothing else", names, want)
	}
}

func TestVersion(t *testing.T) {
	h := newHarness(credentials.Key{})
	if err := cli.Run(context.Background(), []string{"version"}, h.deps, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := h.stdout.String(); got != "1.2.3\n" {
		t.Errorf("version printed %q, want %q", got, "1.2.3\n")
	}
}

func TestArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"none", nil, "command"},
		{"unknown", []string{"stop"}, `"stop"`},
		{"run without config", []string{"run"}, "--config"},
		{"run with a stray argument", []string{"run", "--config", "/x", "extra"}, "extra"},
		{"run with an unknown flag", []string{"run", "--other"}, "other"},
		{"version with an argument", []string{"version", "extra"}, "extra"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(credentials.Key{})
			var stderr bytes.Buffer
			err := cli.Run(context.Background(), c.args, h.deps, &stderr)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Run = %v, want an error with %q", err, c.want)
			}
			if h.clientNew.Load() != 0 || h.fetchCall.Load() != 0 {
				t.Error("a dependency ran")
			}
		})
	}
}
