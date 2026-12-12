package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/google/uuid"

	"github.com/arcorbis/action-runner-scaler/internal/cli"
	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/runner/runnertest"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"github.com/arcorbis/action-runner-scaler/internal/scaler/scalertest"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
	"github.com/arcorbis/action-runner-scaler/internal/tart/tarttest"
)

const (
	machineName  = "invented-machine"
	machineDelay = 10 * time.Minute
	requestID    = int64(7001)
	// removedRunnerID is the ID that GitHub gives each runner of the log test.
	removedRunnerID = 9101
	runnerPattern   = `^canary-host-small-[0-9a-f]{8}$`
	// messageCanary is planted in the text of the errors of a run.
	messageCanary = "canary-message"
	// homeCanary is a directory above the bootstrap token.
	homeCanary = "/home/canary"
	// laterThanTheFirstPause is a wait past the first pause of a class.
	laterThanTheFirstPause = 2 * time.Minute
)

// canaries are the planted values that no line of a log may hold.
var canaries = []string{jitSentinel, tokenSentinel, keyBody, hostLabel, homeCanary, messageCanary}

// scriptedSession serves the messages of one job to the real listener, then blocks like an idle long poll.
type scriptedSession struct {
	// started receives the runner name once the runtime saw its container.
	started <-chan string
	// completed releases the JobCompleted message of the first job.
	completed chan struct{}
	// again releases the second wave: two JobAvailable at once.
	again chan struct{}
	// completedAgain releases the JobCompleted messages of the second wave.
	completedAgain chan struct{}

	mu       sync.Mutex
	polls    [][2]int
	acked    []int
	acquired [][]int64
	closed   int
	served   int
}

func (s *scriptedSession) Session() scaleset.RunnerScaleSetSession {
	return scaleset.RunnerScaleSetSession{SessionID: uuid.New(), Statistics: &scaleset.RunnerScaleSetStatistic{}}
}

func (s *scriptedSession) GetMessage(ctx context.Context, lastMessageID, maxCapacity int) (*scaleset.RunnerScaleSetMessage, error) {
	s.mu.Lock()
	s.polls = append(s.polls, [2]int{lastMessageID, maxCapacity})
	step := s.served
	s.served++
	s.mu.Unlock()
	switch step {
	case 0:
		return &scaleset.RunnerScaleSetMessage{
			MessageID:  1,
			Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 1},
			JobAvailableMessages: []*scaleset.JobAvailable{
				{JobMessageBase: jobOf(requestID)},
			},
		}, nil
	case 1:
		select {
		case name := <-s.started:
			return &scaleset.RunnerScaleSetMessage{
				MessageID:  2,
				Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 1},
				JobStartedMessages: []*scaleset.JobStarted{
					{RunnerName: name, JobMessageBase: jobOf(requestID)},
				},
			}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case 2:
		select {
		case <-s.completed:
			return &scaleset.RunnerScaleSetMessage{
				MessageID:  3,
				Statistics: &scaleset.RunnerScaleSetStatistic{},
				JobCompletedMessages: []*scaleset.JobCompleted{
					{Result: "succeeded", JobMessageBase: jobOf(requestID)},
				},
			}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case 3:
		select {
		case <-s.again:
			return &scaleset.RunnerScaleSetMessage{
				MessageID:  4,
				Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 2},
				JobAvailableMessages: []*scaleset.JobAvailable{
					{JobMessageBase: jobOf(requestID + 1)},
					{JobMessageBase: jobOf(requestID + 2)},
				},
			}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case 4:
		message := &scaleset.RunnerScaleSetMessage{MessageID: 5, Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 2}}
		for range 2 {
			select {
			case name := <-s.started:
				message.JobStartedMessages = append(message.JobStartedMessages, &scaleset.JobStarted{RunnerName: name, JobMessageBase: jobOf(0)})
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return message, nil
	case 5:
		select {
		case <-s.completedAgain:
			return &scaleset.RunnerScaleSetMessage{
				MessageID:  6,
				Statistics: &scaleset.RunnerScaleSetStatistic{},
				JobCompletedMessages: []*scaleset.JobCompleted{
					{Result: "succeeded", JobMessageBase: jobOf(0)}, {Result: "succeeded", JobMessageBase: jobOf(0)},
				},
			}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *scriptedSession) DeleteMessage(_ context.Context, messageID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acked = append(s.acked, messageID)
	return nil
}

func (s *scriptedSession) AcquireJobs(_ context.Context, requestIDs []int64) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acquired = append(s.acquired, slices.Clone(requestIDs))
	return requestIDs, nil
}

func (s *scriptedSession) Close(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	return nil
}

func (s *scriptedSession) snapshot() (polls [][2]int, acked []int, acquired [][]int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.polls), slices.Clone(s.acked), slices.Clone(s.acquired)
}

// scriptedClient is the scale set service: it creates scale sets, issues JIT configurations and opens the one session.
type scriptedClient struct {
	*fakeClient
	session github.Session
}

func (c scriptedClient) MessageSessionClient(context.Context, int, string) (github.Session, error) {
	return c.session, nil
}

// recordingPodman returns a fake podman whose machine is stopped, and whose runtime sends the name of each runner it starts.
func recordingPodman(started chan<- string) *fakePodman {
	return &fakePodman{
		Runtime:  &runnertest.Runtime{OnRun: func(request runner.Request) { started <- request.Name }},
		Commands: &podmantest.Commands{State: podmantest.Stopped, Outputs: map[string]string{loadRead: "0.50 0.40 0.30 1/90 77\nMemAvailable:    2097152 kB\n"}},
		Repairer: &scalertest.Repairer{},
	}
}

// loadRead is the command that reads the load of the podman machine for a summary.
const loadRead = "machine ssh " + machineName + " cat /proc/loadavg /proc/meminfo"

// withoutLoadReads returns the podman commands without the load reads of the summaries and the inspect before each.
func withoutLoadReads(commands []string) []string {
	var kept []string
	for _, command := range commands {
		if command == loadRead {
			kept = kept[:len(kept)-1]
			continue
		}
		kept = append(kept, command)
	}
	return kept
}

// invocationOf returns the podman invocation that the real runtime runs for the request.
func invocationOf(t *testing.T, request runner.Request) podman.Invocation {
	t.Helper()
	invocation, err := podman.BuildInvocation(request)
	if err != nil {
		t.Fatal(err)
	}
	return invocation
}

// TestRunOneJobEndToEnd runs the real listener, scaler, capacity and machine over a fake scale set service and a fake runtime.
func TestRunOneJobEndToEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 4)
		session := &scriptedSession{started: started, completed: make(chan struct{}), again: make(chan struct{}), completedAgain: make(chan struct{})}
		fake := recordingPodman(started)
		client := scriptedClient{newFakeClient(), session}
		deps := cli.Dependencies{
			NewClient: func(scaleset.ClientWithGitHubAppConfig) (github.Client, error) { return client, nil },
			NewListener: func(session github.Session, config listener.Config) (github.Listener, error) {
				return listener.New(session, config)
			},
			NewPodman: func(string, []string, *slog.Logger) (cli.Podman, error) { return fake, nil },
			FetchKey: func(context.Context, string, credentials.Token, string) (credentials.Key, error) {
				return credentials.Key{}, nil
			},
			LoadToken: credentials.LoadToken,
			LookupEnv: func(string) (string, bool) { return "", false },
			Getpid:    func() int { return 4242 },
			Version:   "1.2.3",
		}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 2}, machineName)
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		var logs syncWriter
		logs.target = &stderr
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, deps, &logs) }()
		synctest.Wait()

		// JobAvailable, assigned 1: the request is acquired and one container runs.
		polls, acked, acquired := session.snapshot()
		if want := [][]int64{{requestID}}; !slices.EqualFunc(acquired, want, slices.Equal) {
			t.Errorf("AcquireJobs received %v, want %v", acquired, want)
		}
		requests, stopped, commands := fake.Requests(), fake.Stopped(), withoutLoadReads(fake.Calls())
		if len(requests) != 1 {
			t.Fatalf("%d containers started, want 1", len(requests))
		}
		invocation := invocationOf(t, requests[0])
		name := requests[0].Name
		if !regexp.MustCompile(runnerPattern).MatchString(name) {
			t.Errorf("container name %q does not match %s", name, runnerPattern)
		}
		label := podman.ClassLabel + "=small"
		if i := slices.Index(invocation.Arguments, label); i < 1 || invocation.Arguments[i-1] != "--label" {
			t.Errorf("arguments %q hold no --label %s", invocation.Arguments, label)
		}
		for _, argument := range invocation.Arguments {
			if strings.Contains(argument, jitSentinel) {
				t.Errorf("argument %q holds the JIT configuration", argument)
			}
		}
		if n := countContaining(invocation.Environment, jitSentinel); n != 1 {
			t.Errorf("environment %q holds the JIT configuration %d times, want once", invocation.Environment, n)
		}
		// Adopt lists first and starts the machine; Run then finds it running.
		inspect := "machine inspect --format {{.State}} " + machineName
		wantCommands := []string{inspect, "machine start " + machineName, inspect}
		if !slices.Equal(commands, wantCommands) {
			t.Errorf("podman commands = %q, want %q", commands, wantCommands)
		}

		// JobStarted names the runner of the container; it is acked and starts nothing.
		if want := []int{1, 2}; !slices.Equal(acked, want) {
			t.Errorf("acked %v before the exit, want %v", acked, want)
		}

		// The machine stays up while the container runs, however long.
		time.Sleep(2 * machineDelay)
		synctest.Wait()
		stopped, commands = fake.Stopped(), withoutLoadReads(fake.Calls())
		if len(stopped) != 0 || slices.Contains(commands, "machine stop "+machineName) {
			t.Fatalf("the machine or the container stopped while the job runs: containers %q, commands %q", stopped, commands)
		}

		// The container exits, then JobCompleted with assigned 0.
		fake.Exit(0)
		synctest.Wait()
		close(session.completed)
		synctest.Wait()
		polls, acked, acquired = session.snapshot()
		requests, stopped, commands = fake.Requests(), fake.Stopped(), withoutLoadReads(fake.Calls())
		if len(requests) != 1 {
			t.Errorf("%d containers started after the job, want 1", len(requests))
		}
		if want := []int{1, 2, 3}; !slices.Equal(acked, want) {
			t.Errorf("acked %v, want each message once: %v", acked, want)
		}
		if want := [][2]int{{0, 2}, {1, 2}, {2, 2}, {3, 2}}; !slices.Equal(polls, want) {
			t.Errorf("polls (last message, capacity) = %v, want %v", polls, want)
		}
		if len(acquired) != 1 {
			t.Errorf("AcquireJobs called %d times, want 1", len(acquired))
		}
		if !strings.Contains(logs.String(), `"event_name":"runner.exited"`) || !strings.Contains(logs.String(), `"runner.id":"`+runner.ID(name)+`"`) {
			t.Errorf("the log has no exit of %s: %s", name, logs.String())
		}
		if len(stopped) != 0 {
			t.Errorf("containers %q stopped, want none: the runner exited by itself", stopped)
		}

		// Two jobs at once: both places are free again, so exactly two new containers start.
		close(session.again)
		synctest.Wait()
		_, acked, acquired = session.snapshot()
		requests, stopped, commands = fake.Requests(), fake.Stopped(), withoutLoadReads(fake.Calls())
		if want := [][]int64{{requestID}, {requestID + 1, requestID + 2}}; !slices.EqualFunc(acquired, want, slices.Equal) {
			t.Errorf("AcquireJobs received %v, want %v", acquired, want)
		}
		if len(requests) != 3 {
			t.Fatalf("%d containers started in all, want 3", len(requests))
		}
		names := map[string]bool{name: true}
		for _, next := range requests[1:] {
			names[next.Name] = true
		}
		if len(names) != 3 {
			t.Errorf("container names %v, want three distinct", names)
		}
		if want := []int{1, 2, 3, 4, 5}; !slices.Equal(acked, want) {
			t.Errorf("acked %v, want %v", acked, want)
		}
		fake.Exit(1)
		fake.Exit(2)
		synctest.Wait()
		close(session.completedAgain)
		synctest.Wait()
		_, acked, _ = session.snapshot()
		requests, stopped, commands = fake.Requests(), fake.Stopped(), withoutLoadReads(fake.Calls())
		if want := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(acked, want) {
			t.Errorf("acked %v, want each message once: %v", acked, want)
		}
		if len(requests) != 3 || len(stopped) != 0 {
			t.Errorf("%d containers started, %q stopped, want 3 and none", len(requests), stopped)
		}

		// Before the idle delay the machine runs; after it, the machine stops once nothing runs.
		time.Sleep(machineDelay - time.Second)
		synctest.Wait()
		commands = withoutLoadReads(fake.Calls())
		if slices.Contains(commands, "machine stop "+machineName) {
			t.Fatalf("the machine stopped before the idle delay: %q", commands)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		commands = withoutLoadReads(fake.Calls())
		wantCommands = append(wantCommands, inspect, inspect, "ps --quiet", "machine stop "+machineName)
		// A summary after the stop inspects the stopped machine and never starts it.
		if !slices.Equal(commands[:min(len(commands), len(wantCommands))], wantCommands) || slices.ContainsFunc(commands[min(len(commands), len(wantCommands)):], func(c string) bool { return c != inspect }) {
			t.Errorf("podman commands = %q, want %q, then inspects only", commands, wantCommands)
		}

		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if session.closed != 1 {
			t.Errorf("session closed %d times, want 1", session.closed)
		}
		records := loggingtest.CheckLines(t, logs.String(), canaries...)
		completed := 0
		for _, record := range records {
			if record.Body == "Getting next message" {
				t.Errorf("a poll line at %s reached the log, want none at INFO and above", record.Level)
			}
			if record.Event == "job.completed" && record.Attributes["vcs.repository.name"].String() == "budget" && record.Attributes["cicd.pipeline.result"].String() == "success" {
				completed++
			}
		}
		if completed != 3 {
			t.Errorf("%d job.completed lines of budget with success, want 3", completed)
		}
		loaded := 0
		for _, record := range records {
			if load, ok := record.Attributes["system.cpu.load_average.1m"]; ok && record.Event == "scaleset.summary" && load.Any() == 0.5 {
				loaded++
			}
		}
		if loaded == 0 {
			t.Errorf("no scaleset.summary with the machine's load 0.5 after the interval:\n%s", logs.String())
		}
	})
}

// jobOf returns the base of a job message of the CI workflow of the budget repository, for the runner request ID.
func jobOf(requestID int64) scaleset.JobMessageBase {
	return scaleset.JobMessageBase{
		RunnerRequestID: requestID,
		RepositoryName:  "budget",
		OwnerName:       "arcorbis",
		JobWorkflowRef:  "arcorbis/budget/.github/workflows/ci.yml@refs/heads/develop",
		JobDisplayName:  "Tests",
		WorkflowRunID:   41,
	}
}

// channelSession serves each message the test sends to one poll, and blocks like an idle long poll in between.
type channelSession struct {
	messages chan *scaleset.RunnerScaleSetMessage
}

func (s channelSession) Session() scaleset.RunnerScaleSetSession {
	return scaleset.RunnerScaleSetSession{SessionID: uuid.New(), Statistics: &scaleset.RunnerScaleSetStatistic{}}
}

func (s channelSession) GetMessage(ctx context.Context, _, _ int) (*scaleset.RunnerScaleSetMessage, error) {
	select {
	case message := <-s.messages:
		return message, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (channelSession) DeleteMessage(context.Context, int) error { return nil }

func (channelSession) AcquireJobs(_ context.Context, requestIDs []int64) ([]int64, error) {
	return requestIDs, nil
}

func (channelSession) Close(context.Context) error { return nil }

// repairingPodman runs no container, and repairs with the real runtime over the fake podman binary, which fails
// every command with an output that holds messageCanary.
type repairingPodman struct {
	*runnertest.Runtime
	*podmantest.Commands
	scaler.Repairer
}

// logDependencies returns the dependencies of a run over the session and the runtime of fake, whose repairer it
// builds over the test binary as podman.
func logDependencies(fakeGitHub *fakeClient, session github.Session, fake *repairingPodman) cli.Dependencies {
	client := scriptedClient{fakeGitHub, session}
	return cli.Dependencies{
		NewClient: func(scaleset.ClientWithGitHubAppConfig) (github.Client, error) { return client, nil },
		NewListener: func(session github.Session, config listener.Config) (github.Listener, error) {
			return listener.New(session, config)
		},
		NewPodman: func(_ string, _ []string, logger *slog.Logger) (cli.Podman, error) {
			binary, err := os.Executable()
			if err != nil {
				return nil, err
			}
			real, err := podman.New(binary, []string{
				podmantest.Switch + "=1",
				podmantest.Stderr + "=storage " + messageCanary,
				podmantest.Exit + "=125",
			})
			if err != nil {
				return nil, err
			}
			real.Logger = logger
			fake.Repairer = real
			return fake, nil
		},
		FetchKey: func(context.Context, string, credentials.Token, string) (credentials.Key, error) {
			return credentials.Key{}, nil
		},
		LoadToken: credentials.LoadToken,
		LookupEnv: func(string) (string, bool) { return "", false },
		Getpid:    func() int { return 4242 },
		Version:   "1.2.3",
	}
}

// TestTheLogOfARunHoldsOnlyLinesOfTheStandard runs one job after three early exits that pause the class and a repair
// that fails, then checks every line of the log against the data model and the catalogue. GitHub holds each runner
// that exits early, which the scaler removes.
func TestTheLogOfARunHoldsOnlyLinesOfTheStandard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := channelSession{messages: make(chan *scaleset.RunnerScaleSetMessage)}
		fake := &repairingPodman{Runtime: &runnertest.Runtime{}, Commands: &podmantest.Commands{State: podmantest.Stopped}}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 1}, machineName)
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		logs := &syncWriter{target: &stderr}
		done := make(chan error, 1)
		client := newFakeClient()
		client.Found = &scaleset.RunnerReference{ID: removedRunnerID, RunnerScaleSetID: scaleSetIDs["small"]}
		go func() {
			done <- cli.Run(ctx, []string{"run", "--config", path}, logDependencies(client, session, fake), logs)
		}()
		synctest.Wait()

		messageID := 0
		send := func(assigned int, edit func(*scaleset.RunnerScaleSetMessage)) {
			messageID++
			message := &scaleset.RunnerScaleSetMessage{MessageID: messageID, Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: assigned}}
			if edit != nil {
				edit(message)
			}
			session.messages <- message
			synctest.Wait()
		}
		send(1, func(m *scaleset.RunnerScaleSetMessage) {
			m.JobAvailableMessages = []*scaleset.JobAvailable{{JobMessageBase: jobOf(requestID)}}
		})
		// Each runner exits before it takes a job: the third exit pauses the class, which starts nothing until the pause ends.
		for n := range 3 {
			fake.Exit(n)
			synctest.Wait()
			send(1, nil)
		}
		if got := len(fake.Requests()); got != 3 {
			t.Fatalf("%d runners started before the end of the pause, want 3", got)
		}
		time.Sleep(laterThanTheFirstPause)
		send(1, nil)
		requests := fake.Requests()
		if len(requests) != 4 {
			t.Fatalf("%d runners started after the pause, want 4", len(requests))
		}
		send(1, func(m *scaleset.RunnerScaleSetMessage) {
			m.JobStartedMessages = []*scaleset.JobStarted{{RunnerName: requests[3].Name, JobMessageBase: jobOf(requestID)}}
		})
		fake.Exit(3)
		synctest.Wait()
		send(0, func(m *scaleset.RunnerScaleSetMessage) {
			m.JobCompletedMessages = []*scaleset.JobCompleted{{Result: "succeeded", JobMessageBase: jobOf(requestID)}}
		})
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}

		records := loggingtest.CheckLines(t, logs.String(), canaries...)
		if failed := eventsOf(records, logging.EventRepairStepFailed); len(failed) != 2 {
			t.Fatalf("%d repair.step.failed lines, want 2: the repair did not run podman", len(failed))
		}
		if removed := eventsOf(records, logging.EventRunnerRemoved); len(removed) != 3 {
			t.Errorf("%d runner.removed lines, want 3: one per early exit", len(removed))
		}
		if got := client.Removed(); !slices.Equal(got, []int64{removedRunnerID, removedRunnerID, removedRunnerID}) {
			t.Errorf("removed runner IDs %v, want the found runner once per early exit", got)
		}
		if paused := eventsOf(records, logging.EventRunnerClassPaused); len(paused) != 1 {
			t.Errorf("%d runner.class.paused lines, want 1", len(paused))
		}
		if first, last := records[0].Event, records[len(records)-1].Event; first != logging.EventScalerStarted || last != logging.EventScalerStopped {
			t.Errorf("the log runs from %s to %s, want from scaler.started to scaler.stopped", first, last)
		}
		order := []string{logging.EventScaleSetServing, logging.EventRunnerStarted, logging.EventRunnerExited}
		indexes := make([]int, len(order))
		for i, event := range order {
			indexes[i] = slices.IndexFunc(records, func(r loggingtest.Record) bool { return r.Event == event })
		}
		if slices.Contains(indexes, -1) || !slices.IsSorted(indexes) {
			t.Errorf("the first lines of %v are at %v, want each present and in that order", order, indexes)
		}
	})
}

// TestAFailedRunEndsItsLogWithItsOnlyFatalLine fails a run after the bootstrap token is read.
func TestAFailedRunEndsItsLogWithItsOnlyFatalLine(t *testing.T) {
	h := newHarness(credentials.Key{})
	token := writeToken(t)
	h.fetchErr = fmt.Errorf("read the key with %s: %w", token, errors.New(messageCanary))
	path := writeConfig(t, token, map[string]int{"small": 1}, "")
	var stderr bytes.Buffer
	if code := cli.Main(context.Background(), []string{"run", "--config", path}, h.deps, &stderr); code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	if h.fetchCall.Load() == 0 {
		t.Fatal("the run failed before it read the key: the test proves nothing")
	}
	records := loggingtest.CheckLines(t, stderr.String(), canaries...)
	var fatal []string
	for _, record := range records {
		if record.Level >= logging.LevelFatal {
			fatal = append(fatal, record.Event)
		}
	}
	if last := records[len(records)-1]; !slices.Equal(fatal, []string{logging.EventScalerFailed}) || last.Event != logging.EventScalerFailed {
		t.Errorf("FATAL lines %v, last line %s, want one scaler.failed, last", fatal, last.Event)
	}
}

// eventsOf returns the records of the event, in order.
func eventsOf(records []loggingtest.Record, event string) []loggingtest.Record {
	var found []loggingtest.Record
	for _, record := range records {
		if record.Event == event {
			found = append(found, record)
		}
	}
	return found
}

func countContaining(values []string, part string) int {
	n := 0
	for _, value := range values {
		if strings.Contains(value, part) {
			n++
		}
	}
	return n
}

// syncWriter is a log destination safe for the goroutines of the run.
type syncWriter struct {
	mu     sync.Mutex
	target *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.target.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.target.String()
}

// sessionsByScaleSet opens the session of each scale set ID.
type sessionsByScaleSet struct {
	*fakeClient
	sessions map[int]github.Session
}

func (c sessionsByScaleSet) MessageSessionClient(_ context.Context, id int, _ string) (github.Session, error) {
	return c.sessions[id], nil
}

// TestAMacOSJobRunsInATartVMBesideAContainerJob runs the real listeners, scalers, machine and tart runtime over a fake
// scale set service, fake tart and ssh programs and a fake podman runtime.
func TestAMacOSJobRunsInATartVMBesideAContainerJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 4)
		fake := recordingPodman(started)
		vms := &tarttest.Commands{Image: "invented-runner-macos", IP: "192.0.2.10"}
		small := channelSession{messages: make(chan *scaleset.RunnerScaleSetMessage)}
		macOS := channelSession{messages: make(chan *scaleset.RunnerScaleSetMessage)}
		client := sessionsByScaleSet{newFakeClient(), map[int]github.Session{11: small, 14: macOS}}
		deps := cli.Dependencies{
			NewClient: func(scaleset.ClientWithGitHubAppConfig) (github.Client, error) { return client, nil },
			NewListener: func(session github.Session, config listener.Config) (github.Listener, error) {
				return listener.New(session, config)
			},
			NewPodman: func(string, []string, *slog.Logger) (cli.Podman, error) { return fake, nil },
			NewTart: func(config tart.Config, logger *slog.Logger) (runner.Runtime, error) {
				config.Commands = vms
				runtime, err := tart.New(config)
				if err != nil {
					return nil, err
				}
				runtime.Logger = logger
				return runtime, nil
			},
			FetchKey: func(context.Context, string, credentials.Token, string) (credentials.Key, error) {
				return credentials.Key{}, nil
			},
			LoadToken: credentials.LoadToken,
			LookupEnv: func(string) (string, bool) { return "", false },
			Getpid:    func() int { return 4242 },
			Version:   "1.2.3",
		}
		path := writeMacOSConfig(t, writeToken(t), map[string]int{"small": 1}, machineName)
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		logs := &syncWriter{target: &stderr}
		done := make(chan error, 1)
		go func() { done <- cli.Run(ctx, []string{"run", "--config", path}, deps, logs) }()
		synctest.Wait()

		messageID := 0
		send := func(session channelSession, assigned int, edit func(*scaleset.RunnerScaleSetMessage)) {
			messageID++
			message := &scaleset.RunnerScaleSetMessage{MessageID: messageID, Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: assigned}}
			edit(message)
			session.messages <- message
			synctest.Wait()
		}
		available := func(id int64) func(*scaleset.RunnerScaleSetMessage) {
			return func(message *scaleset.RunnerScaleSetMessage) {
				message.JobAvailableMessages = []*scaleset.JobAvailable{{JobMessageBase: jobOf(id)}}
			}
		}
		jobStarted := func(name string) func(*scaleset.RunnerScaleSetMessage) {
			return func(message *scaleset.RunnerScaleSetMessage) {
				message.JobStartedMessages = []*scaleset.JobStarted{{RunnerName: name, JobMessageBase: jobOf(0)}}
			}
		}

		// One job for each scale set: one container and one VM run.
		send(small, 1, available(requestID))
		send(macOS, 1, available(requestID+1))
		requests := fake.Requests()
		if len(requests) != 1 || requests[0].Class.Name != "small" {
			t.Fatalf("containers started %v, want one of the small class", requests)
		}
		starts := vms.Starts()
		if len(starts) != 2 {
			t.Fatalf("tart and ssh started %d processes, want the VM and its runner: %v", len(starts), starts)
		}
		vm := strings.TrimPrefix(starts[0].Call, "/opt/invented/tart run --no-graphics ")
		if !regexp.MustCompile(`^canary-host-macos-[0-9a-f]{8}$`).MatchString(vm) {
			t.Fatalf("first process %q does not boot a VM of the macos class", starts[0].Call)
		}
		if starts[1].Input != jitSentinel+"\n" {
			t.Errorf("the runner of the VM received %q on its input, want the JIT configuration", starts[1].Input)
		}
		for _, call := range vms.Calls() {
			if strings.Contains(call, jitSentinel) {
				t.Errorf("call %q holds the JIT configuration", call)
			}
		}
		send(small, 1, jobStarted(requests[0].Name))
		send(macOS, 1, jobStarted(vm))

		// The container exits; the machine stops after its idle delay, whatever the VM does.
		fake.Exit(0)
		synctest.Wait()
		time.Sleep(machineDelay + time.Second)
		synctest.Wait()
		if !slices.Contains(fake.Calls(), "machine stop "+machineName) {
			t.Errorf("the machine still runs beside the VM: %q", fake.Calls())
		}
		if !slices.Equal(vms.VMs(), []string{vm}) {
			t.Errorf("VMs %q, want %s running", vms.VMs(), vm)
		}

		// The VM's runner exits: the VM is deleted.
		vms.End(1, 0)
		synctest.Wait()
		if left := vms.VMs(); len(left) != 0 {
			t.Errorf("VMs %q left after the runner exited", left)
		}

		// Both places are free: one more job of each class runs.
		send(small, 1, available(requestID+2))
		send(macOS, 1, available(requestID+3))
		if got := len(fake.Requests()); got != 2 {
			t.Errorf("%d containers started in all, want 2", got)
		}
		if got := len(vms.Starts()); got != 4 {
			t.Errorf("%d processes started in all, want 4: a second VM and its runner", got)
		}

		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		fake.ExitAll()
		vms.End(3, 0)
		synctest.Wait()
		loggingtest.CheckLines(t, logs.String(), canaries...)
	})
}
