package scaler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Jobs acquires the jobs a scale set is offered.
type Jobs interface {
	AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error)
}

// Registrations registers the runners of one scale set with GitHub and removes them.
type Registrations interface {
	// JITConfig returns the encoded just-in-time configuration of the runner name, or an empty string when the service issued none.
	JITConfig(ctx context.Context, name string) (string, error)
	// Remove reports whether GitHub deregistered the runner. A busy runner returns false.
	// A runner that GitHub does not hold returns false and ErrNotRegistered.
	Remove(ctx context.Context, name string) (bool, error)
}

// ErrNotRegistered reports a runner that GitHub does not hold: no job can reach it.
var ErrNotRegistered = errors.New("runner not registered")

// Repairer repairs the container runtime of a paused class.
type Repairer interface {
	// Repair checks and repairs the runtime, then pulls the image. It logs each step with the class and returns once every step ran.
	Repair(ctx context.Context, class runner.ClassName, image string)
}

// Places grants the resources of the runners of a class. *runner.Allocator shares one budget between classes, and
// *runner.Pool gives each class a fixed number of places.
type Places interface {
	// Want records the number of jobs of the class that wait for a runner.
	Want(class runner.ClassName, waiting int)
	// TryAcquire grants a runner of the class without waiting, or fails with an error wrapping runner.ErrFull.
	TryAcquire(class runner.ClassName) (release func(), err error)
	// Adopt counts an existing runner of the class, even beyond the limit.
	Adopt(class runner.ClassName) (release func(), err error)
	// Free returns the number of runners of the class that fit now.
	Free(class runner.ClassName) (int, error)
}

// Message is what the scale set reports in one poll. The zero value reports nothing.
type Message struct {
	// Available holds the runner request ID of each job offered to the scale set.
	Available []int64
	// JobsAssigned holds each job assigned to the scale set.
	JobsAssigned []Job
	// JobsStarted holds each job started, with the runner that took it.
	JobsStarted []Job
	// JobsCompleted holds each job completed, with its result.
	JobsCompleted []Job
	// Assigned is the number of jobs assigned to the scale set. Nil when the poll carries no statistics.
	Assigned *int
}

// Config holds what a Scaler needs. Every field but Random and Logger is required.
type Config struct {
	Host          string
	Class         runner.Class
	Image         string
	Jobs          Jobs
	Registrations Registrations
	Runtime       runner.Runtime
	Places        Places
	// IdleDelay is how long a runner may wait for its job before Scale stops it, when more run than are wanted. It is above zero.
	IdleDelay time.Duration
	// Repairer runs the repair when the class pauses. Nil skips the repair.
	Repairer Repairer
	// Metrics counts the polls, the jobs, the exits and the failed removals. Nil counts nothing.
	Metrics Metrics
	// Now is the clock of the crash-loop breaker. Nil reads the system clock.
	Now func() time.Time
	// Online is called when a new runner becomes online, with the time its launch began.
	Online func(time.Time)
	// Random is the source of the runner name suffix. Nil reads from the system random generator.
	Random io.Reader
	// Logger receives one record per runner start, adoption, stop, exit and removal, and per pause of the class. Nil discards them.
	Logger *slog.Logger
}

// Scaler starts a runner container of one size class for each job assigned to its scale set.
// It stops a runner that waited longer than IdleDelay for a job while more run than are wanted.
// A busy runner exits on its own after its one job.
type Scaler struct {
	scaleMu    sync.Mutex
	recovering bool
	config     Config
	logger     *slog.Logger
	metrics    Metrics
	running    atomic.Int64
	// counted holds the runners counted in running, by name.
	countedMu sync.Mutex
	counted   map[string]*tracked
	breaker   breaker
	// desired is the last TotalAssignedJobs seen. scaleMu guards it.
	desired int
	// assigned is when each job that no runner took yet was assigned, by the ID of the job. scaleMu guards it.
	assigned map[string]time.Time
	// ended counts the jobs of desired whose runner exited since, so a wake between two messages does not start a
	// runner for them. countedMu guards it.
	ended int
}

// tracked is what the scaler knows of a counted runner.
type tracked struct {
	started time.Time
	// busy is true once GitHub reported a job started on the runner. An adopted runner is busy: its state is unknown.
	busy bool
	// job is the job that GitHub reported started on the runner, or nil.
	job *Job
	// stopping is true once Stop succeeded; the runner keeps its place until its exit.
	stopping bool
	// completed is true once GitHub reported the job of the runner completed.
	completed bool
	// uncounted is true once desired leaves out the job of the runner: GitHub reports a completion, and the count
	// without its job, before the container exits. It is true for an adopted runner, whose job may have completed
	// before the session opened. Taking such a job out of desired again would forget a queued one.
	uncounted bool
}

// New returns a scaler, or an error naming the field that is missing or invalid.
func New(config Config) (*Scaler, error) {
	switch {
	case config.Host == "":
		return nil, errors.New("Host is missing")
	case config.Class.Name == "":
		return nil, errors.New("Class is missing")
	case config.Image == "":
		return nil, errors.New("Image is missing")
	case config.Jobs == nil:
		return nil, errors.New("Jobs is missing")
	case config.Registrations == nil:
		return nil, errors.New("Registrations is missing")
	case config.Runtime == nil:
		return nil, errors.New("Runtime is missing")
	case config.Places == nil:
		return nil, errors.New("Places is missing")
	case config.IdleDelay <= 0:
		return nil, fmt.Errorf("IdleDelay is %s, want above zero", config.IdleDelay)
	}
	if _, err := runner.NewName(config.Host, config.Class.Name, zeroes{}); err != nil {
		return nil, fmt.Errorf("Host is invalid: %w", err)
	}
	logger := config.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var counter Metrics = noMetrics{}
	if config.Metrics != nil {
		counter = config.Metrics
	}
	return &Scaler{config: config, logger: logger, metrics: counter, counted: map[string]*tracked{}, assigned: map[string]time.Time{}}, nil
}

// Running returns the number of runner containers started and not yet exited.
func (s *Scaler) Running() int {
	return int(s.running.Load())
}

// Scale marks the poll, logs and counts the jobs of the message, acquires the jobs offered and marks the runner of each started job busy.
// It then stops the runners that waited longer than IdleDelay for a job, while more run than are wanted,
// and starts runners until Running reaches the number of jobs assigned.
// A full size class ends the starting without an error: a later message starts the rest.
func (s *Scaler) Scale(ctx context.Context, message Message) error {
	s.scaleMu.Lock()
	defer s.scaleMu.Unlock()
	s.metrics.Polled(s.config.Class.Name)
	s.reportJobs(message)
	if err := s.acquire(ctx, message.Available); err != nil {
		return err
	}
	if message.Assigned != nil {
		s.desired = *message.Assigned
	}
	s.markBusy(message.JobsStarted)
	s.settle(message)
	if s.recovering {
		return nil
	}
	return s.reconcile(ctx)
}

// Wake reconciles the last desired count, as a message does. The allocator wakes a scaler when resources free up
// or the demand of a class changes, so a job waits for no message of its own class. It does nothing while the
// host recovers.
func (s *Scaler) Wake(ctx context.Context) error {
	s.scaleMu.Lock()
	defer s.scaleMu.Unlock()
	if s.recovering {
		return nil
	}
	return s.reconcile(ctx)
}

// reconcile starts and stops runners for the last desired count, and reports the jobs left waiting.
// The caller holds scaleMu.
func (s *Scaler) reconcile(ctx context.Context) error {
	if err := s.stopIdle(ctx); err != nil {
		return err
	}
	defer s.wantRunners()
	for s.Running() < s.wanted() {
		s.wantRunners()
		started, err := s.start(ctx)
		if err != nil {
			return err
		}
		if !started {
			return nil
		}
	}
	return nil
}

// wanted is the last desired count less the jobs that ended since. The caller holds scaleMu.
func (s *Scaler) wanted() int {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	return s.wantedLocked()
}

// wantedLocked is wanted for a caller that also holds countedMu.
func (s *Scaler) wantedLocked() int {
	return max(0, s.desired-s.ended)
}

// settle records the jobs that the message completes. A new count leaves out every job completed so far and every
// runner that exited. The caller holds scaleMu.
func (s *Scaler) settle(message Message) {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	for _, job := range message.JobsCompleted {
		if r, ok := s.counted[job.Runner]; ok {
			r.completed = true
		}
	}
	if message.Assigned == nil {
		return
	}
	s.ended = 0
	for _, r := range s.counted {
		r.uncounted = r.uncounted || r.completed
	}
}

// wantRunners reports to the places the number of jobs that wait for a runner of the class. A paused class reports
// none, so that it holds back no other class.
func (s *Scaler) wantRunners() {
	waiting := max(0, s.wanted()-s.Running())
	if s.breaker.isPaused(s.now()) {
		waiting = 0
	}
	s.config.Places.Want(s.config.Class.Name, waiting)
}

// markBusy marks the runner of each started job busy. A runner that is not counted is ignored.
func (s *Scaler) markBusy(jobs []Job) {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	for _, job := range jobs {
		if r, ok := s.counted[job.Runner]; ok {
			r.busy = true
			s.breaker.tookJob()
		}
	}
}

// stopIdle stops the oldest runners that are not busy and waited longer than IdleDelay, as many as run beyond
// the desired count. A runner already stopped counts as gone, though it keeps its place until its exit.
// A failure on one runner does not keep the others from being stopped; the failures are returned together.
func (s *Scaler) stopIdle(ctx context.Context) error {
	type idle struct {
		name    string
		started time.Time
		waited  time.Duration
	}
	now := time.Now()
	s.countedMu.Lock()
	surplus := s.Running() - s.wantedLocked()
	var candidates []idle
	for name, r := range s.counted {
		if r.stopping {
			surplus--
			continue
		}
		if waited := now.Sub(r.started); !r.busy && waited > s.config.IdleDelay {
			candidates = append(candidates, idle{name, r.started, waited})
		}
	}
	s.countedMu.Unlock()
	slices.SortFunc(candidates, func(a, b idle) int {
		return cmp.Or(a.started.Compare(b.started), strings.Compare(a.name, b.name))
	})
	var failures []error
	for _, c := range candidates[:max(0, min(surplus, len(candidates)))] {
		if err := s.config.Runtime.Stop(ctx, c.name); err != nil {
			failures = append(failures, fmt.Errorf("stop idle runner %s: %w", c.name, err))
			continue
		}
		s.countedMu.Lock()
		if r, ok := s.counted[c.name]; ok {
			r.stopping = true
		}
		s.countedMu.Unlock()
		s.logger.Info("runner stopped", s.runnerAttributes(logging.EventRunnerStopped, c.name,
			slog.String(logging.AttributeStopReason, logging.StopReasonIdle),
			logging.Seconds(logging.AttributeIdleDuration, c.waited))...)
	}
	return errors.Join(failures...)
}

func (s *Scaler) acquire(ctx context.Context, requestIDs []int64) error {
	if len(requestIDs) == 0 {
		return nil
	}
	if _, err := s.config.Jobs.AcquireJobs(ctx, requestIDs); err != nil {
		return fmt.Errorf("acquire jobs: %w", err)
	}
	return nil
}

// start runs one runner container. It reports false, without an error, when the size class is full or paused.
func (s *Scaler) start(ctx context.Context) (started bool, err error) {
	class := s.config.Class
	if s.breaker.isPaused(s.now()) {
		return false, nil
	}
	release, err := s.config.Places.TryAcquire(class.Name)
	if errors.Is(err, runner.ErrFull) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	name, err := runner.NewName(s.config.Host, class.Name, s.config.Random)
	if err != nil {
		release()
		return false, fmt.Errorf("name a runner: %w", err)
	}
	online := make(chan struct{})
	launched := time.Now()
	exited, err := s.launch(ctx, name, sync.OnceFunc(func() { close(online) }))
	if err != nil {
		release()
		return false, fmt.Errorf("start runner %s: %w", name, err)
	}
	s.track(ctx, logging.EventRunnerStarted, name, false, exited, online, release, launched)
	return true, nil
}

func (s *Scaler) launch(ctx context.Context, name string, online func()) (<-chan struct{}, error) {
	config, err := s.config.Registrations.JITConfig(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("generate the JIT configuration: %w", err)
	}
	if config == "" {
		return nil, errors.New("generate the JIT configuration: the service returned none")
	}
	exited, err := s.config.Runtime.Run(ctx, runner.Request{
		Name:      name,
		Class:     s.config.Class,
		Image:     s.config.Image,
		JITConfig: config,
		Online:    online,
		Job:       func() []slog.Attr { return s.takenJob(name) },
	})
	if err != nil {
		return nil, fmt.Errorf("run the container: %w", err)
	}
	return exited, nil
}

// zeroes is a source of zero bytes, used to check the host name once.
type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// track counts a runner, logs the event, and releases its place once exited is closed.
// The event is runner.started or runner.adopted.
// A runner started now is idle until a job starts on it; an adopted one is busy.
// Each exit is counted with its reason.
// A runner that exits before it took a job, unless the end of ctx caused the exit, is removed from GitHub.
// An exit of a runner that took no job and that neither Stop nor the end of ctx caused is an early exit. What is left
// of its container is removed.
// A panic in the exit watcher is written as scaler.panicked and exits the process.
func (s *Scaler) track(ctx context.Context, event, name string, busy bool, exited, online <-chan struct{}, release func(), launched time.Time) {
	entry := &tracked{started: time.Now(), busy: busy, uncounted: event == logging.EventRunnerAdopted}
	s.countedMu.Lock()
	s.counted[name] = entry
	s.countedMu.Unlock()
	s.running.Add(1)
	s.logger.Info(strings.ReplaceAll(event, ".", " "), s.runnerAttributes(event, name)...)
	go func() {
		defer logging.Recover(s.logger)
		if online != nil {
			s.watchOnline(ctx, name, entry.started, launched, online, exited)
		}
		<-exited
		s.running.Add(-1)
		s.countedMu.Lock()
		delete(s.counted, name)
		busy, stopping := entry.busy, entry.stopping
		if busy && !entry.uncounted {
			s.ended++
		}
		s.countedMu.Unlock()
		cancelled := ctx.Err() != nil
		// The breaker counts an early exit before the release, which wakes the classes: a pause it starts holds
		// back the start that the release would allow.
		var early earlyCount
		if !busy && !stopping && !cancelled {
			early = s.countEarlyExit()
		}
		release()
		s.logger.Info("runner exited", s.runnerAttributes(logging.EventRunnerExited, name,
			logging.Seconds(logging.AttributeDuration, time.Since(entry.started)),
			slog.Bool(logging.AttributeBusy, busy))...)
		s.metrics.RunnerExited(s.config.Class.Name, exitReason(busy, stopping, cancelled))
		if busy || cancelled {
			return
		}
		s.remove(ctx, name)
		if !stopping {
			s.earlyExit(ctx, name, early)
			// Podman can leave the container of a failed start in place.
			if err := s.config.Runtime.Stop(ctx, name); err != nil {
				s.logger.Error("runner stop failed", s.runnerAttributes(logging.EventRunnerStopFailed, name, logging.Error(err))...)
			}
		}
	}()
}

// removeDead removes the managed runners of the class that no longer run, and returns their names: none of them is
// adopted, removed or not. A runtime that cannot name them returns none.
func (s *Scaler) removeDead(ctx context.Context) []string {
	lister, ok := s.config.Runtime.(runner.DeadLister)
	if !ok {
		return nil
	}
	found, err := lister.ListDead(ctx, s.config.Class.Name)
	if err != nil {
		s.logger.Warn("dead runners not listed", logging.Event(logging.EventRunnerDeadListFailed),
			slog.String(logging.AttributeClass, string(s.config.Class.Name)), logging.Error(err))
		return nil
	}
	var dead []string
	for _, name := range found {
		if name == s.config.Image || !runner.IsName(s.config.Host, s.config.Class.Name, name) {
			continue
		}
		dead = append(dead, name)
		if err := s.config.Runtime.Stop(ctx, name); err != nil {
			s.logger.Error("runner stop failed", s.runnerAttributes(logging.EventRunnerStopFailed, name, logging.Error(err))...)
			continue
		}
		s.logger.Warn("dead runner removed", s.runnerAttributes(logging.EventRunnerDeadRemoved, name)...)
	}
	return dead
}

// remove deletes the registration of a runner that exited before it took a job. A failure is logged and counted,
// and does not stop the class.
func (s *Scaler) remove(ctx context.Context, name string) bool {
	removed, err := s.config.Registrations.Remove(ctx, name)
	if errors.Is(err, ErrNotRegistered) {
		return false
	}
	if err != nil {
		s.logger.Error("runner not removed", s.runnerAttributes(logging.EventRunnerRemoveFailed, name, logging.Error(err))...)
		s.metrics.RegistrationError(err)
		return false
	}
	if removed {
		s.logger.Info("runner removed", s.runnerAttributes(logging.EventRunnerRemoved, name)...)
	}
	return removed
}

// runnerAttributes returns the event, the runner ID and the class, followed by more.
func (s *Scaler) runnerAttributes(event, name string, more ...any) []any {
	return append([]any{
		logging.Event(event),
		slog.String(logging.AttributeRunnerID, runner.ID(name)),
		slog.String(logging.AttributeClass, string(s.config.Class.Name)),
	}, more...)
}

// Runners returns the number of counted runners waiting for a job and the number running one.
func (s *Scaler) Runners() (available, busy int) {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	for _, r := range s.counted {
		if r.busy {
			busy++
		} else {
			available++
		}
	}
	return available, busy
}

func (s *Scaler) isCounted(name string) bool {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	_, ok := s.counted[name]
	return ok
}

// Adopt counts the containers of the size class left by a previous run, each holding a place until it exits.
// A surplus runner is stopped only after GitHub accepts its deregistration.
// A name already counted is skipped.
// A failure on one name does not keep the others from being adopted; the failures are returned together.
func (s *Scaler) Adopt(ctx context.Context) error {
	class := s.config.Class.Name
	names, err := s.config.Runtime.List(ctx, class)
	if err != nil {
		return fmt.Errorf("list the %s containers: %w", class, err)
	}
	dead := s.removeDead(ctx)
	free, err := s.config.Places.Free(class)
	if err != nil {
		return err
	}
	var candidates []string
	for _, name := range names {
		if !s.isCounted(name) && !slices.Contains(candidates, name) && !slices.Contains(dead, name) {
			candidates = append(candidates, name)
		}
	}
	surplus := len(candidates) - free
	for i := len(candidates) - 1; i >= 0 && surplus > 0 && ctx.Err() == nil; i-- {
		if stopped, _ := s.retire(ctx, candidates[i], logging.StopReasonSurplus, false); stopped {
			s.metrics.RunnerExited(class, "surplus")
			candidates[i] = ""
			surplus--
		}
	}
	var failures []error
	for _, name := range candidates {
		if name == "" {
			continue
		}
		release, err := s.config.Places.Adopt(class)
		if err != nil {
			failures = append(failures, fmt.Errorf("adopt container %s: %w", name, err))
			continue
		}
		exited, err := s.config.Runtime.Wait(ctx, name)
		if err != nil {
			release()
			failures = append(failures, fmt.Errorf("wait for container %s: %w", name, err))
			continue
		}
		s.track(ctx, logging.EventRunnerAdopted, name, true, exited, nil, release, time.Time{})
	}
	return errors.Join(failures...)
}
