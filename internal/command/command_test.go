package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/google/uuid"

	"github.com/arcorbis/action-runner-scaler/internal/bootstrap"
	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/secrets"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

const (
	tokenSentinel = "invented-bootstrap-token"
	jitSentinel   = "invented-jit-configuration"
	// keyBody is the base64 of "KEYSENTINEL".
	keyBody      = "S0VZU0VOVElORUw="
	keyPEM       = "-----BEGIN PRIVATE KEY-----\n" + keyBody + "\n-----END PRIVATE KEY-----\n"
	secretID     = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	fakeBwsName  = "bws-fake"
	organization = "https://github.com/invented-org"
)

// TestMain makes the test binary the fake bws when a symlink named fakeBwsName runs it.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == fakeBwsName {
		out, _ := json.Marshal(map[string]string{"value": keyPEM})
		os.Stdout.Write(out)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fetchedKey runs the real secrets.Fetch against the fake bws, outside any bubble.
func fetchedKey(t *testing.T, token bootstrap.Token) secrets.Key {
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
	key, err := secrets.Fetch(ctx, path, token, secretID)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func writeToken(t *testing.T) string {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "bootstrap")
	if err := os.Mkdir(directory, 0o700); err != nil {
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
		"host":                 "invented-host",
		"architecture":         "ARM64",
		"image":                "registry.invented/runner:1.0.0@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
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
var scaleSetIDs = map[sizeclass.Name]int{"small": 11, "medium": 12, "large": 13}

type fakeSession struct {
	scaleSetID int
	owner      string
	closes     *atomic.Int64
	closeError atomic.Value // context error at Close
	closedCtx  chan error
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
	return nil
}

type fakeClient struct {
	mu       sync.Mutex
	config   scaleset.ClientWithGitHubAppConfig
	sessions map[int]*fakeSession
	closes   atomic.Int64
	// sessionError fails MessageSessionClient for that scale set ID.
	sessionError map[int]error
}

func (c *fakeClient) GetRunnerGroupByName(context.Context, string) (*scaleset.RunnerGroup, error) {
	return nil, errors.New("unused")
}
func (c *fakeClient) GetRunnerScaleSet(context.Context, int, string) (*scaleset.RunnerScaleSet, error) {
	return nil, nil
}
func (c *fakeClient) CreateRunnerScaleSet(_ context.Context, set *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	name := strings.TrimPrefix(set.Name, "invented-host-")
	return &scaleset.RunnerScaleSet{ID: scaleSetIDs[sizeclass.Name(name)], Name: set.Name}, nil
}
func (c *fakeClient) UpdateRunnerScaleSet(context.Context, int, *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	return nil, errors.New("unused")
}
func (c *fakeClient) GenerateJitRunnerConfig(context.Context, *scaleset.RunnerScaleSetJitRunnerSetting, int) (*scaleset.RunnerScaleSetJitRunnerConfig, error) {
	return &scaleset.RunnerScaleSetJitRunnerConfig{EncodedJITConfig: jitSentinel}, nil
}
func (c *fakeClient) MessageSessionClient(_ context.Context, id int, owner string) (Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.sessionError[id]; err != nil {
		return nil, err
	}
	s := &fakeSession{scaleSetID: id, owner: owner, closes: &c.closes, closedCtx: make(chan error, 4)}
	c.sessions[id] = s
	return s, nil
}

type fakeListener struct {
	config listener.Config
	run    func(ctx context.Context, scaler listener.Scaler) error
}

func (l *fakeListener) Run(ctx context.Context, scaler listener.Scaler) error {
	return l.run(ctx, scaler)
}

type fakePodman struct {
	mu      sync.Mutex
	path    string
	env     []string
	outputs [][]string
	listed  []sizeclass.Name
	waited  []string
	// hostCPUs is what HostCPUs returns; zero means 16. hostErr, when set, replaces it.
	hostCPUs int
	hostErr  error
	started  []containerspec.Invocation
	existing map[sizeclass.Name][]string
	gone     []chan struct{}
}

func (p *fakePodman) Run(_ context.Context, invocation containerspec.Invocation) (<-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.started = append(p.started, invocation)
	return p.channel(), nil
}
func (p *fakePodman) Stop(context.Context, string) error { return nil }
func (p *fakePodman) Wait(_ context.Context, name string) (<-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waited = append(p.waited, name)
	return p.channel(), nil
}
func (p *fakePodman) List(_ context.Context, class sizeclass.Name) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listed = append(p.listed, class)
	return p.existing[class], nil
}
func (p *fakePodman) CPUSet(context.Context, string) ([]int, error) { return []int{0}, nil }
func (p *fakePodman) HostCPUs(context.Context) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hostErr != nil {
		return 0, p.hostErr
	}
	if p.hostCPUs == 0 {
		return 16, nil
	}
	return p.hostCPUs, nil
}
func (p *fakePodman) Output(_ context.Context, arguments ...string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.outputs = append(p.outputs, arguments)
	if len(arguments) > 1 && arguments[1] == "inspect" {
		return "running\n", nil
	}
	return "", nil
}

// channel returns a channel that finish closes. The caller holds mu.
func (p *fakePodman) channel() chan struct{} {
	c := make(chan struct{})
	p.gone = append(p.gone, c)
	return c
}

// finish ends every container, so that no goroutine of the scaler stays blocked.
func (p *fakePodman) finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.gone {
		close(c)
	}
	p.gone = nil
}

// harness holds the fakes of one run and the Dependencies built on them.
type harness struct {
	client    *fakeClient
	podman    *fakePodman
	listeners map[int]*fakeListener
	// behaviour is the Run of the listener of a scale set ID. Default: wait for the context.
	behaviour map[int]func(ctx context.Context, scaler listener.Scaler) error
	token     string
	key       secrets.Key
	fetchErr  error
	fetchCall atomic.Int64
	clientNew atomic.Int64
	mu        sync.Mutex
	deps      Dependencies
	stdout    bytes.Buffer
}

func newHarness(key secrets.Key) *harness {
	h := &harness{
		client:    &fakeClient{sessions: map[int]*fakeSession{}, sessionError: map[int]error{}},
		podman:    &fakePodman{existing: map[sizeclass.Name][]string{}},
		listeners: map[int]*fakeListener{},
		behaviour: map[int]func(context.Context, listener.Scaler) error{},
		key:       key,
	}
	h.deps = Dependencies{
		NewClient: func(config scaleset.ClientWithGitHubAppConfig) (Client, error) {
			h.clientNew.Add(1)
			h.client.config = config
			return h.client, nil
		},
		NewListener: func(session Session, config listener.Config) (Listener, error) {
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
		NewPodman: func(path string, environment []string, _ *slog.Logger) (Podman, error) {
			h.podman.path, h.podman.env = path, environment
			return h.podman, nil
		},
		FetchKey: func(_ context.Context, _ string, token bootstrap.Token, _ string) (secrets.Key, error) {
			h.fetchCall.Add(1)
			h.token = token.Reveal()
			return h.key, h.fetchErr
		},
		LoadToken: bootstrap.Load,
		Version:   "1.2.3",
		Stdout:    &h.stdout,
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
		h := newHarness(secrets.Key{})
		h.podman.existing["small"] = []string{"invented-host-small-aaaaaaaa"}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 2, "medium": 3}, "")
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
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
			if session.owner != "invented-host" {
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
		if !slices.Equal(h.podman.waited, []string{"invented-host-small-aaaaaaaa"}) {
			t.Errorf("adopted %q, want the container of the previous run", h.podman.waited)
		}
		slices.Sort(h.podman.listed)
		if !slices.Equal(h.podman.listed, []sizeclass.Name{"medium", "small"}) {
			t.Errorf("listed classes %q, want both", h.podman.listed)
		}
		if len(h.podman.outputs) != 0 {
			t.Errorf("podman Output called %q without a machine", h.podman.outputs)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		h.podman.finish()
	})
}

func TestMachineWrapsTheRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(secrets.Key{})
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "invented-machine")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, []string{"run", "--config", path}, h.deps, &bytes.Buffer{}) }()
		synctest.Wait()
		h.podman.mu.Lock()
		inspected := slices.ContainsFunc(h.podman.outputs, func(a []string) bool {
			return slices.Equal(a, []string{"machine", "inspect", "--format", "{{.State}}", "invented-machine"})
		})
		h.podman.mu.Unlock()
		if !inspected {
			t.Errorf("the machine was not inspected: %q", h.podman.outputs)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v", err)
		}
		h.podman.finish()
	})
}

func TestOneListenerFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(secrets.Key{})
		boom := errors.New("invented listener failure")
		h.behaviour[12] = func(context.Context, listener.Scaler) error { return boom }
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1, "large": 1}, "")
		err := Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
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
		h.podman.finish()
	})
}

func TestFirstErrorIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(secrets.Key{})
		first := errors.New("invented first failure")
		h.behaviour[11] = func(context.Context, listener.Scaler) error { return first }
		// The second class fails after the first cancelled it, with an error of its own.
		h.behaviour[12] = func(ctx context.Context, _ listener.Scaler) error {
			<-ctx.Done()
			return errors.New("invented second failure")
		}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		err := Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
		if !errors.Is(err, first) || !strings.Contains(err.Error(), `"small"`) {
			t.Fatalf("Run = %v, want the first failure of small", err)
		}
		h.podman.finish()
	})
}

func TestSessionFailureNamesTheClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(secrets.Key{})
		boom := errors.New("invented session failure")
		h.client.sessionError[11] = boom
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		err := Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), `"small"`) {
			t.Fatalf("Run = %v, want the session error of small", err)
		}
		if got := h.client.closes.Load(); got != 1 {
			t.Errorf("%d sessions closed, want the one opened", got)
		}
		h.podman.finish()
	})
}

func TestCancelStopsEveryClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(secrets.Key{})
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1, "medium": 1}, "")
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, []string{"run", "--config", path}, h.deps, &bytes.Buffer{}) }()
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
		h.podman.finish()
	})
}

func TestAdoptFailureNamesTheClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(secrets.Key{})
		h.deps.NewPodman = func(string, []string, *slog.Logger) (Podman, error) {
			return failingList{h.podman}, nil
		}
		ran := false
		h.behaviour[11] = func(context.Context, listener.Scaler) error { ran = true; return nil }
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		err := Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), `"small"`) || !strings.Contains(err.Error(), "invented list failure") {
			t.Fatalf("Run = %v, want the adopt error of small", err)
		}
		if ran {
			t.Error("the listener ran after a failed adoption")
		}
		h.podman.finish()
	})
}

type failingList struct{ *fakePodman }

func (failingList) List(context.Context, sizeclass.Name) ([]string, error) {
	return nil, errors.New("invented list failure")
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
			h := newHarness(secrets.Key{})
			arguments := c.setup(t, h)
			// The bound fails a run that wrongly goes on to serve, instead of hanging.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			err := Run(ctx, arguments, h.deps, &bytes.Buffer{})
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
	h := newHarness(secrets.Key{})
	h.deps.NewClient = func(scaleset.ClientWithGitHubAppConfig) (Client, error) {
		return nil, errors.New("invented client failure")
	}
	path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
	err := Run(context.Background(), []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "invented client failure") {
		t.Fatalf("Run = %v", err)
	}
}

func TestLogsHoldNoSecret(t *testing.T) {
	token, err := bootstrap.Load(writeToken(t))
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
		go func() { done <- Run(ctx, []string{"run", "--config", path}, h.deps, &stderr) }()
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		h.podman.finish()
		synctest.Wait()

		if h.client.config.GitHubAppAuth.PrivateKey != keyPEM {
			t.Fatal("the client did not receive the key: the test proves nothing")
		}
		if len(h.podman.started) != 1 || !strings.Contains(strings.Join(h.podman.started[0].Environment, " "), jitSentinel) {
			t.Fatal("no runner started with the JIT configuration: the test proves nothing")
		}
		logs := stderr.String()
		if !strings.Contains(logs, "runner started") {
			t.Fatalf("logs lack the runner start: %q", logs)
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

func TestVersion(t *testing.T) {
	h := newHarness(secrets.Key{})
	if err := Run(context.Background(), []string{"version"}, h.deps, &bytes.Buffer{}); err != nil {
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
			h := newHarness(secrets.Key{})
			var stderr bytes.Buffer
			err := Run(context.Background(), c.args, h.deps, &stderr)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Run = %v, want an error with %q", err, c.want)
			}
			if h.clientNew.Load() != 0 || h.fetchCall.Load() != 0 {
				t.Error("a dependency ran")
			}
		})
	}
}

func TestThePoolGetsTheCPUCountOfTheHost(t *testing.T) {
	// Four small runners need four CPUs and the host keeps one: five CPUs fit, four do not.
	cases := []struct {
		hostCPUs int
		fits     bool
	}{{5, true}, {4, false}}
	for _, c := range cases {
		t.Run(strconv.Itoa(c.hostCPUs), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(secrets.Key{})
				h.podman.hostCPUs = c.hostCPUs
				path := writeConfig(t, writeToken(t), map[string]int{"small": 4}, "")
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan error, 1)
				go func() { done <- Run(ctx, []string{"run", "--config", path}, h.deps, &bytes.Buffer{}) }()
				synctest.Wait()
				if c.fits {
					if h.listener(11) == nil {
						t.Error("no listener runs although the classes fit")
					}
					cancel()
					if err := <-done; err != nil {
						t.Fatalf("Run = %v", err)
					}
					h.podman.finish()
					return
				}
				cancel()
				err := <-done
				if err == nil || !strings.Contains(err.Error(), "4") || !strings.Contains(err.Error(), "3") {
					t.Fatalf("Run = %v, want an error naming the 4 CPUs needed and the 3 usable", err)
				}
				if h.clientNew.Load() != 0 {
					t.Error("GitHub was reached")
				}
			})
		})
	}
}

func TestAHostCPUCountFailureStopsTheStart(t *testing.T) {
	h := newHarness(secrets.Key{})
	h.podman.hostErr = errors.New("invented info failure")
	path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := Run(ctx, []string{"run", "--config", path}, h.deps, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "invented info failure") {
		t.Fatalf("Run = %v, want the failure", err)
	}
	if h.clientNew.Load() != 0 {
		t.Error("GitHub was reached")
	}
}
