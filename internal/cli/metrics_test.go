package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
)

// metricsAddress is the listen address of the configurations of these tests.
const metricsAddress = "127.0.0.1:9464"

// withFields rewrites the configuration at path with the fields added, and returns the path.
func withFields(t *testing.T, path string, fields map[string]any) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var tree map[string]any
	if err := json.Unmarshal(content, &tree); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		tree[key] = value
	}
	if content, err = json.Marshal(tree); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// idleListener is a listener that no client reaches: Accept waits for Close.
type idleListener struct {
	once   sync.Once
	closed chan struct{}
}

func newIdleListener() *idleListener {
	return &idleListener{closed: make(chan struct{})}
}

func (l *idleListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}

func (l *idleListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *idleListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9464}
}

func (l *idleListener) isClosed() bool {
	select {
	case <-l.closed:
		return true
	default:
		return false
	}
}

// metricsRun is a run whose metrics endpoint listens on an idle listener, and whose registry the test reads.
type metricsRun struct {
	*harness
	mu        sync.Mutex
	addresses []string
	idle      *idleListener
	registry  *metrics.Registry
	logs      syncWriter
	cancel    context.CancelFunc
	done      chan error
}

func newMetricsRun(key credentials.Key) *metricsRun {
	r := &metricsRun{harness: newHarness(key), idle: newIdleListener(), done: make(chan error, 1)}
	r.logs.target = &bytes.Buffer{}
	r.deps.ListenMetrics = func(address string) (net.Listener, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.addresses = append(r.addresses, address)
		return r.idle, nil
	}
	r.deps.NewMetrics = func(config metrics.Config) *metrics.Registry {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.registry = metrics.New(config)
		return r.registry
	}
	return r
}

// start runs the configuration at path until stop.
func (r *metricsRun) start(path string) {
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.done <- cli.Run(ctx, []string{"run", "--config", path}, r.deps, &r.logs) }()
}

// stop cancels the run and returns its error.
func (r *metricsRun) stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	err := <-r.done
	r.podman.ExitAll()
	return err
}

func (r *metricsRun) built() *metrics.Registry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registry
}

func (r *metricsRun) compare(t *testing.T, want string, names ...string) {
	t.Helper()
	registry := r.built()
	if registry == nil {
		t.Fatal("the run built no registry")
	}
	if err := testutil.GatherAndCompare(registry.Gatherer(), strings.NewReader(want), names...); err != nil {
		t.Error(err)
	}
}

func TestARunWithoutAMetricsObjectServesNoMetrics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMetricsRun(credentials.Key{})
		r.start(writeConfig(t, writeToken(t), map[string]int{"small": 1}, ""))
		synctest.Wait()
		if err := r.stop(t); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if len(r.addresses) != 0 || r.built() != nil {
			t.Errorf("listened on %q and built a registry without a metrics object", r.addresses)
		}
		for _, record := range loggingtest.CheckLines(t, r.logs.String()) {
			if record.Event == "metrics.serving" {
				t.Error("metrics.serving was written without a metrics object")
			}
		}
	})
}

func TestARunServesTheMetricsOfItsClassesAndMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMetricsRun(credentials.Key{})
		r.podman.Commands.Outputs = map[string]string{
			"machine ssh " + machineName + " cat /proc/loadavg /proc/meminfo": "0.50 0.40 0.30 1/90 77\nMemAvailable:    2097152 kB\n",
		}
		path := writeMacOSConfig(t, writeToken(t), map[string]int{"small": 2, "medium": 3}, machineName)
		r.start(withFields(t, path, map[string]any{"metrics": map[string]any{"listen": metricsAddress}}))
		synctest.Wait()

		if !slices.Equal(r.addresses, []string{metricsAddress}) {
			t.Errorf("listened on %q, want %s once", r.addresses, metricsAddress)
		}
		r.compare(t, `
# HELP runner_scaler_build_info Always 1, with the version of the scaler as a label.
# TYPE runner_scaler_build_info gauge
runner_scaler_build_info{version="1.2.3"} 1
# HELP runner_scaler_max_runners Largest number of runners of the class at once.
# TYPE runner_scaler_max_runners gauge
runner_scaler_max_runners{runner_class="macos"} 2
runner_scaler_max_runners{runner_class="medium"} 3
runner_scaler_max_runners{runner_class="small"} 2
# HELP runner_scaler_class_paused 1 while the class is paused after repeated early exits, 0 otherwise.
# TYPE runner_scaler_class_paused gauge
runner_scaler_class_paused{runner_class="macos"} 0
runner_scaler_class_paused{runner_class="medium"} 0
runner_scaler_class_paused{runner_class="small"} 0
# HELP runner_scaler_machine_load1 Load average over one minute of the machine that runs the runners of the class.
# TYPE runner_scaler_machine_load1 gauge
runner_scaler_machine_load1{runner_class="medium"} 0.5
runner_scaler_machine_load1{runner_class="small"} 0.5
# HELP runner_scaler_machine_memory_available_bytes Memory available to new processes on the machine that runs the runners of the class, in bytes.
# TYPE runner_scaler_machine_memory_available_bytes gauge
runner_scaler_machine_memory_available_bytes{runner_class="medium"} 2.147483648e+09
runner_scaler_machine_memory_available_bytes{runner_class="small"} 2.147483648e+09
`, "runner_scaler_build_info", "runner_scaler_max_runners", "runner_scaler_class_paused", "runner_scaler_machine_load1",
			"runner_scaler_machine_memory_available_bytes")
		if got, err := testutil.GatherAndCount(r.built().Gatherer(), "cicd_worker_count"); err != nil || got != 6 {
			t.Errorf("%d cicd_worker_count series, %v, want two per class", got, err)
		}

		if err := r.stop(t); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !r.idle.isClosed() {
			t.Error("the endpoint still listens after the run")
		}
		records := loggingtest.CheckLines(t, r.logs.String(), hostLabel, metricsAddress, "9464")
		serving := slices.IndexFunc(records, func(record loggingtest.Record) bool { return record.Event == "metrics.serving" })
		first := slices.IndexFunc(records, func(record loggingtest.Record) bool { return record.Event == "scaleset.serving" })
		if serving < 0 || first < serving {
			t.Errorf("metrics.serving at line %d, scaleset.serving at %d, want metrics.serving first", serving, first)
		}
	})
}

func TestTheLogLevelOfTheConfigurationAppliesToTheRun(t *testing.T) {
	for _, c := range []struct {
		level string
		want  bool
	}{{"", false}, {"DEBUG", true}} {
		synctest.Test(t, func(t *testing.T) {
			r := newMetricsRun(credentials.Key{})
			path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
			if c.level != "" {
				path = withFields(t, path, map[string]any{"log_level": c.level})
			}
			r.start(path)
			synctest.Wait()
			r.listener(11).config.Logger.Info("Getting next message")
			if err := r.stop(t); err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
			polls := 0
			for _, record := range loggingtest.CheckLines(t, r.logs.String()) {
				if record.Body == "Getting next message" && record.Level == slog.LevelDebug {
					polls++
				}
			}
			if got := polls == 1; got != c.want {
				t.Errorf("log_level %q: %d DEBUG poll lines, want them written: %v", c.level, polls, c.want)
			}
		})
	}
}

func TestAFailedCloseOfASessionCountsAListenerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMetricsRun(credentials.Key{})
		r.client.closeError = errors.New("canary close failure")
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		r.start(withFields(t, path, map[string]any{"metrics": map[string]any{"listen": metricsAddress}}))
		synctest.Wait()
		if err := r.stop(t); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		r.compare(t, `
# HELP cicd_system_errors_total Failures of a component of the scaler, by component and by the Go type of the error.
# TYPE cicd_system_errors_total counter
cicd_system_errors_total{cicd_system_component="listener",error_type="*errors.errorString"} 1
`, "cicd_system_errors_total")
	})
}

// Planted values of a job: no label value may hold one of them.
const (
	plantedJob      = "canary-job-name"
	plantedWorkflow = "canary-workflow"
	plantedBranch   = "canary-branch"
	plantedJobID    = "canary-job-id"
	plantedRunID    = 987654321
)

// plantedJobOf returns the base of a job message that holds the planted values.
func plantedJobOf() scaleset.JobMessageBase {
	return scaleset.JobMessageBase{
		RunnerRequestID:  31,
		RepositoryName:   "budget",
		OwnerName:        "arcorbis",
		JobWorkflowRef:   "arcorbis/budget/.github/workflows/" + plantedWorkflow + ".yml@refs/heads/" + plantedBranch,
		JobDisplayName:   plantedJob,
		WorkflowRunID:    plantedRunID,
		JobID:            plantedJobID,
		QueueTime:        time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC),
		RunnerAssignTime: time.Date(2026, 12, 15, 4, 0, 40, 0, time.UTC),
		FinishTime:       time.Date(2026, 12, 15, 4, 5, 40, 0, time.UTC),
	}
}

func TestNoLabelValueOfARunHoldsARunnerAJobOrAWorkflowName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMetricsRun(credentials.Key{})
		messages := make(chan *scaleset.RunnerScaleSetMessage)
		r.behaviour[11] = func(ctx context.Context, scaler listener.Scaler) error {
			for {
				select {
				case message := <-messages:
					if err := scaler.Scale(ctx, message); err != nil {
						return err
					}
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		send := func(assigned int, edit func(*scaleset.RunnerScaleSetMessage)) {
			message := &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: assigned}}
			if edit != nil {
				edit(message)
			}
			messages <- message
			synctest.Wait()
		}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		r.start(withFields(t, path, map[string]any{"metrics": map[string]any{"listen": metricsAddress}}))
		synctest.Wait()
		send(1, func(m *scaleset.RunnerScaleSetMessage) {
			m.JobAssignedMessages = []*scaleset.JobAssigned{{JobMessageBase: plantedJobOf()}}
		})
		requests := r.podman.Requests()
		if len(requests) != 1 {
			t.Fatalf("%d runners started, want 1", len(requests))
		}
		runnerName := requests[0].Name
		send(1, func(m *scaleset.RunnerScaleSetMessage) {
			m.JobStartedMessages = []*scaleset.JobStarted{{RunnerName: runnerName, JobMessageBase: plantedJobOf()}}
		})
		r.podman.ExitAll()
		synctest.Wait()
		send(0, func(m *scaleset.RunnerScaleSetMessage) {
			m.JobCompletedMessages = []*scaleset.JobCompleted{{RunnerName: runnerName, Result: "succeeded", JobMessageBase: plantedJobOf()}}
		})

		hidden := []string{runnerName, hostLabel, plantedJob, plantedWorkflow, plantedBranch, plantedJobID, "987654321"}
		families, err := r.built().Gatherer().Gather()
		if err != nil {
			t.Fatal(err)
		}
		values := 0
		for _, family := range families {
			for _, metric := range family.GetMetric() {
				for _, label := range metric.GetLabel() {
					values++
					for _, text := range hidden {
						if strings.Contains(label.GetValue(), text) {
							t.Errorf("%s{%s=%q} holds %q", family.GetName(), label.GetName(), label.GetValue(), text)
						}
					}
				}
			}
		}
		if values == 0 {
			t.Fatal("no label value: the check proves nothing")
		}
		r.compare(t, `
# HELP runner_scaler_runner_exits_total Runners of the class that ended, by reason.
# TYPE runner_scaler_runner_exits_total counter
runner_scaler_runner_exits_total{reason="job",runner_class="small"} 1
`, "runner_scaler_runner_exits_total")
		if got, err := testutil.GatherAndCount(r.built().Gatherer(), "runner_scaler_job_queue_duration_seconds", "runner_scaler_job_duration_seconds"); err != nil || got != 2 {
			t.Errorf("%d job series, %v, want the queue and the duration of the job", got, err)
		}
		if err := r.stop(t); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	})
}

func TestAListenFailureStopsTheRunBeforeGitHubWithoutTheAddress(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	address := taken.Addr().String()
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(credentials.Key{})
	h.deps.ListenMetrics = cli.DefaultDependencies().ListenMetrics
	h.deps.NewMetrics = cli.DefaultDependencies().NewMetrics
	path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
	path = withFields(t, path, map[string]any{"metrics": map[string]any{"listen": address}})
	var stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	code := cli.Main(ctx, []string{"run", "--config", path}, h.deps, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if h.clientNew.Load() != 0 || h.fetchCall.Load() != 0 {
		t.Error("the run reached Bitwarden or GitHub after the listen failure")
	}
	err = cli.Run(ctx, []string{"run", "--config", path}, h.deps, io.Discard)
	if err == nil {
		t.Fatal("Run = nil, want the listen failure")
	}
	for _, text := range []string{"127.0.0.1", port} {
		if strings.Contains(err.Error(), text) {
			t.Errorf("the error %q holds %q", err, text)
		}
		if strings.Contains(stderr.String(), text) {
			t.Errorf("the log holds %q:\n%s", text, stderr.String())
		}
	}
	failed := 0
	for _, record := range loggingtest.CheckLines(t, stderr.String()) {
		if record.Event == "scaler.failed" {
			failed++
		}
	}
	if failed != 1 {
		t.Errorf("%d scaler.failed lines, want 1:\n%s", failed, stderr.String())
	}
}

// metricLine matches the sample of runner_scaler_max_runners of the small class.
var metricLine = regexp.MustCompile(`(?m)^runner_scaler_max_runners\{runner_class="small"\} 2$`)

func TestTheEndpointOfARunAnswersAScrapeOnLoopback(t *testing.T) {
	h := newHarness(credentials.Key{})
	h.deps.NewMetrics = cli.DefaultDependencies().NewMetrics
	addresses := make(chan string, 1)
	h.deps.ListenMetrics = func(string) (net.Listener, error) {
		listener, err := metrics.Listen("127.0.0.1:0")
		if err == nil {
			addresses <- listener.Addr().String()
		}
		return listener, err
	}
	path := writeConfig(t, writeToken(t), map[string]int{"small": 2}, "")
	path = withFields(t, path, map[string]any{"metrics": map[string]any{"listen": metricsAddress}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs syncWriter
	logs.target = &bytes.Buffer{}
	done := make(chan error, 1)
	go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, h.deps, &logs) }()
	address := <-addresses
	url := "http://" + address + "/metrics"
	deadline := time.Now().Add(20 * time.Second)
	var body string
	for time.Now().Before(deadline) && !metricLine.MatchString(body) {
		response, err := http.Get(url)
		if err == nil {
			content, _ := io.ReadAll(response.Body)
			response.Body.Close()
			body = string(content)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !metricLine.MatchString(body) {
		t.Fatalf("the scrape holds no maximum of 2 for the small class:\n%s", body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	h.podman.ExitAll()
	if _, err := http.Get(url); err == nil {
		t.Error("the endpoint still answers after the run")
	}
}

func TestAFailureOfTheIdleMachineCountsAPodmanError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMetricsRun(credentials.Key{})
		r.podman.Commands.PSErr = errors.New("canary ps failure")
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, machineName)
		r.start(withFields(t, path, map[string]any{"metrics": map[string]any{"listen": metricsAddress}}))
		synctest.Wait()
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		r.compare(t, `
# HELP cicd_system_errors_total Failures of a component of the scaler, by component and by the Go type of the error.
# TYPE cicd_system_errors_total counter
cicd_system_errors_total{cicd_system_component="podman",error_type="*errors.errorString"} 1
`, "cicd_system_errors_total")
		if err := r.stop(t); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	})
}

func TestTheDefaultPodmanCountsOnTheRegistryOfTheRun(t *testing.T) {
	program := filepath.Join(t.TempDir(), "podman")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	registry := metrics.New(metrics.Config{})
	containers, err := cli.DefaultDependencies().NewPodman(program, nil, logger, registry)
	if err != nil {
		t.Fatalf("NewPodman: %v", err)
	}
	if runtime, ok := containers.(*podman.Runtime); !ok || runtime.Logger != logger || runtime.Metrics != podman.Recorder(registry) {
		t.Errorf("NewPodman = %T, want a podman runtime that logs to the run's logger and counts on its registry", containers)
	}
}

// brokenListener fails every Accept.
type brokenListener struct{ *idleListener }

func (*brokenListener) Accept() (net.Conn, error) {
	return nil, errors.New("canary accept failure")
}

func TestAFailureOfTheEndpointStopsTheRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newMetricsRun(credentials.Key{})
		r.deps.ListenMetrics = func(string) (net.Listener, error) {
			return &brokenListener{newIdleListener()}, nil
		}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, "")
		err := cli.Run(context.Background(), []string{"run", "--config", withFields(t, path, map[string]any{"metrics": map[string]any{"listen": metricsAddress}})}, r.deps, &r.logs)
		r.podman.ExitAll()
		var endpointError *metrics.EndpointError
		if !errors.As(err, &endpointError) {
			t.Fatalf("Run = %v, want the failure of the endpoint", err)
		}
		records := loggingtest.CheckLines(t, r.logs.String())
		if last := records[len(records)-1]; last.Event != "scaler.failed" || len(eventsOf(records, "scaler.stopped")) != 0 {
			t.Errorf("the log ends with %s, want scaler.failed and no scaler.stopped", last.Event)
		}
	})
}
