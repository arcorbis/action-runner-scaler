package cli_test

import (
	"bytes"
	"context"
	"log/slog"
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
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/podman/podmantest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/runner/runnertest"
	"github.com/arcorbis/action-runner-scaler/internal/scaler/scalertest"
)

const (
	machineName   = "invented-machine"
	machineDelay  = 10 * time.Minute
	requestID     = int64(7001)
	runnerPattern = `^canary-host-small-[0-9a-f]{8}$`
)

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
				{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: requestID}},
			},
		}, nil
	case 1:
		select {
		case name := <-s.started:
			return &scaleset.RunnerScaleSetMessage{
				MessageID:  2,
				Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: 1},
				JobStartedMessages: []*scaleset.JobStarted{
					{RunnerName: name, JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: requestID}},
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
					{Result: "succeeded", JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: requestID}},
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
					{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: requestID + 1}},
					{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: requestID + 2}},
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
				message.JobStartedMessages = append(message.JobStartedMessages, &scaleset.JobStarted{RunnerName: name})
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
					{Result: "succeeded"}, {Result: "succeeded"},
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
	session *scriptedSession
}

func (c scriptedClient) MessageSessionClient(context.Context, int, string) (github.Session, error) {
	return c.session, nil
}

// recordingPodman returns a fake podman whose machine is stopped, and whose runtime sends the name of each runner it starts.
func recordingPodman(started chan<- string) *fakePodman {
	return &fakePodman{
		Runtime:  &runnertest.Runtime{OnRun: func(request runner.Request) { started <- request.Name }},
		Commands: &podmantest.Commands{State: podmantest.Stopped},
		Repairer: &scalertest.Repairer{},
	}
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
		requests, stopped, commands := fake.Requests(), fake.Stopped(), fake.Calls()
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
		stopped, commands = fake.Stopped(), fake.Calls()
		if len(stopped) != 0 || slices.Contains(commands, "machine stop "+machineName) {
			t.Fatalf("the machine or the container stopped while the job runs: containers %q, commands %q", stopped, commands)
		}

		// The container exits, then JobCompleted with assigned 0.
		fake.Exit(0)
		synctest.Wait()
		close(session.completed)
		synctest.Wait()
		polls, acked, acquired = session.snapshot()
		requests, stopped, commands = fake.Requests(), fake.Stopped(), fake.Calls()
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
		requests, stopped, commands = fake.Requests(), fake.Stopped(), fake.Calls()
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
		requests, stopped, commands = fake.Requests(), fake.Stopped(), fake.Calls()
		if want := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(acked, want) {
			t.Errorf("acked %v, want each message once: %v", acked, want)
		}
		if len(requests) != 3 || len(stopped) != 0 {
			t.Errorf("%d containers started, %q stopped, want 3 and none", len(requests), stopped)
		}

		// Before the idle delay the machine runs; after it, the machine stops once nothing runs.
		time.Sleep(machineDelay - time.Second)
		synctest.Wait()
		commands = fake.Calls()
		if slices.Contains(commands, "machine stop "+machineName) {
			t.Fatalf("the machine stopped before the idle delay: %q", commands)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		commands = fake.Calls()
		wantCommands = append(wantCommands, inspect, inspect, "ps --quiet", "machine stop "+machineName)
		if !slices.Equal(commands, wantCommands) {
			t.Errorf("podman commands = %q, want %q", commands, wantCommands)
		}

		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if session.closed != 1 {
			t.Errorf("session closed %d times, want 1", session.closed)
		}
		for _, secret := range []string{jitSentinel, tokenSentinel, keyBody} {
			if strings.Contains(stderr.String(), secret) {
				t.Errorf("the log holds %q", secret)
			}
		}
	})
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
