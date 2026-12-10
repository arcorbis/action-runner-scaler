package command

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

	"github.com/arcorbis/action-runner-scaler/internal/bootstrap"
	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/secrets"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

const (
	machineName   = "invented-machine"
	machineDelay  = 10 * time.Minute
	requestID     = int64(7001)
	runnerPattern = `^invented-host-small-[0-9a-f]{8}$`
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

func (c scriptedClient) MessageSessionClient(context.Context, int, string) (Session, error) {
	return c.session, nil
}

// recordingPodman is a runtime and a podman command that record what they receive. A container ends when exit is called.
type recordingPodman struct {
	started chan string

	mu          sync.Mutex
	invocations []containerspec.Invocation
	gone        []chan struct{}
	stopped     []string
	commands    []string
	machine     string
}

func (p *recordingPodman) Run(_ context.Context, invocation containerspec.Invocation) (<-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.invocations = append(p.invocations, invocation)
	exited := make(chan struct{})
	p.gone = append(p.gone, exited)
	index := slices.Index(invocation.Arguments, "--name")
	p.started <- invocation.Arguments[index+1]
	return exited, nil
}

func (p *recordingPodman) Stop(_ context.Context, name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped = append(p.stopped, name)
	return nil
}

func (p *recordingPodman) Wait(context.Context, string) (<-chan struct{}, error) {
	return make(chan struct{}), nil
}

func (p *recordingPodman) CPUSet(context.Context, string) ([]int, error) { return []int{0}, nil }

func (p *recordingPodman) HostCPUs(context.Context) (int, error) { return 8, nil }

func (p *recordingPodman) List(context.Context, sizeclass.Name) ([]string, error) { return nil, nil }

func (p *recordingPodman) Output(_ context.Context, arguments ...string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.commands = append(p.commands, strings.Join(arguments, " "))
	switch {
	case slices.Equal(arguments, []string{"machine", "inspect", "--format", "{{.State}}", machineName}):
		return p.machine + "\n", nil
	case slices.Equal(arguments, []string{"machine", "start", machineName}):
		p.machine = "running"
	case slices.Equal(arguments, []string{"machine", "stop", machineName}):
		p.machine = "stopped"
	}
	return "", nil
}

// exit ends the container of the nth run.
func (p *recordingPodman) exit(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	close(p.gone[n])
}

func (p *recordingPodman) snapshot() (invocations []containerspec.Invocation, stopped, commands []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.invocations), slices.Clone(p.stopped), slices.Clone(p.commands)
}

// TestRunOneJobEndToEnd runs the real listener, scaler, capacity and machine over a fake scale set service and a fake runtime.
func TestRunOneJobEndToEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 4)
		session := &scriptedSession{started: started, completed: make(chan struct{}), again: make(chan struct{}), completedAgain: make(chan struct{})}
		podman := &recordingPodman{started: started, machine: "stopped"}
		client := scriptedClient{&fakeClient{sessions: map[int]*fakeSession{}, sessionError: map[int]error{}}, session}
		deps := Dependencies{
			NewClient: func(scaleset.ClientWithGitHubAppConfig) (Client, error) { return client, nil },
			NewListener: func(session Session, config listener.Config) (Listener, error) {
				return listener.New(session, config)
			},
			NewPodman: func(string, []string, *slog.Logger) (Podman, error) { return podman, nil },
			FetchKey: func(context.Context, string, bootstrap.Token, string) (secrets.Key, error) {
				return secrets.Key{}, nil
			},
			LoadToken: bootstrap.Load,
			Version:   "1.2.3",
		}
		path := writeConfig(t, writeToken(t), map[string]int{"small": 2}, machineName)
		ctx, cancel := context.WithCancel(context.Background())
		var stderr bytes.Buffer
		var logs syncWriter
		logs.target = &stderr
		done := make(chan error, 1)
		go func() { done <- Run(ctx, []string{"run", "--config", path}, deps, &logs) }()
		synctest.Wait()

		// JobAvailable, assigned 1: the request is acquired and one container runs.
		polls, acked, acquired := session.snapshot()
		if want := [][]int64{{requestID}}; !slices.EqualFunc(acquired, want, slices.Equal) {
			t.Errorf("AcquireJobs received %v, want %v", acquired, want)
		}
		invocations, stopped, commands := podman.snapshot()
		if len(invocations) != 1 {
			t.Fatalf("%d containers started, want 1", len(invocations))
		}
		invocation := invocations[0]
		index := slices.Index(invocation.Arguments, "--name")
		name := invocation.Arguments[index+1]
		if !regexp.MustCompile(runnerPattern).MatchString(name) {
			t.Errorf("container name %q does not match %s", name, runnerPattern)
		}
		label := containerspec.ClassLabel + "=small"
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
		// The host CPU count starts the machine; Adopt and Run then find it running.
		inspect := "machine inspect --format {{.State}} " + machineName
		wantCommands := []string{inspect, "machine start " + machineName, inspect, inspect}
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
		_, stopped, commands = podman.snapshot()
		if len(stopped) != 0 || slices.Contains(commands, "machine stop "+machineName) {
			t.Fatalf("the machine or the container stopped while the job runs: containers %q, commands %q", stopped, commands)
		}

		// The container exits, then JobCompleted with assigned 0.
		podman.exit(0)
		synctest.Wait()
		close(session.completed)
		synctest.Wait()
		polls, acked, acquired = session.snapshot()
		invocations, stopped, commands = podman.snapshot()
		if len(invocations) != 1 {
			t.Errorf("%d containers started after the job, want 1", len(invocations))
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
		if !strings.Contains(logs.String(), `"msg":"runner exited","name":"`+name+`"`) {
			t.Errorf("the log has no exit of %s: %s", name, logs.String())
		}
		if len(stopped) != 0 {
			t.Errorf("containers %q stopped, want none: the runner exited by itself", stopped)
		}

		// Two jobs at once: both places are free again, so exactly two new containers start.
		close(session.again)
		synctest.Wait()
		_, acked, acquired = session.snapshot()
		invocations, stopped, commands = podman.snapshot()
		if want := [][]int64{{requestID}, {requestID + 1, requestID + 2}}; !slices.EqualFunc(acquired, want, slices.Equal) {
			t.Errorf("AcquireJobs received %v, want %v", acquired, want)
		}
		if len(invocations) != 3 {
			t.Fatalf("%d containers started in all, want 3", len(invocations))
		}
		names := map[string]bool{name: true}
		for _, next := range invocations[1:] {
			names[next.Arguments[slices.Index(next.Arguments, "--name")+1]] = true
		}
		if len(names) != 3 {
			t.Errorf("container names %v, want three distinct", names)
		}
		if want := []int{1, 2, 3, 4, 5}; !slices.Equal(acked, want) {
			t.Errorf("acked %v, want %v", acked, want)
		}
		podman.exit(1)
		podman.exit(2)
		synctest.Wait()
		close(session.completedAgain)
		synctest.Wait()
		_, acked, _ = session.snapshot()
		invocations, stopped, commands = podman.snapshot()
		if want := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(acked, want) {
			t.Errorf("acked %v, want each message once: %v", acked, want)
		}
		if len(invocations) != 3 || len(stopped) != 0 {
			t.Errorf("%d containers started, %q stopped, want 3 and none", len(invocations), stopped)
		}

		// Before the idle delay the machine runs; after it, the machine stops once nothing runs.
		time.Sleep(machineDelay - time.Second)
		synctest.Wait()
		_, _, commands = podman.snapshot()
		if slices.Contains(commands, "machine stop "+machineName) {
			t.Fatalf("the machine stopped before the idle delay: %q", commands)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		_, _, commands = podman.snapshot()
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
