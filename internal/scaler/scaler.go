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

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/capacity"
	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/runnername"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

// Jobs acquires the jobs a scale set is offered. scaleset's session client satisfies it.
type Jobs interface {
	AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error)
}

// Configs issues just-in-time runner configurations. *scaleset.Client satisfies it.
type Configs interface {
	GenerateJitRunnerConfig(ctx context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error)
}

// Runtime runs and supervises the runner containers.
type Runtime interface {
	// Run returns once the container is started; exited is closed when it ends.
	Run(ctx context.Context, invocation containerspec.Invocation) (exited <-chan struct{}, err error)
	// Stop removes the container of that name, running or not. A missing container is no error.
	Stop(ctx context.Context, name string) error
	// Wait returns a channel that is closed when the container of that name is gone.
	Wait(ctx context.Context, name string) (<-chan struct{}, error)
	// List returns the names of the containers of a size class, running or not.
	List(ctx context.Context, class sizeclass.Name) ([]string, error)
	// CPUSet returns the CPUs the container of that name is pinned to, in ascending order.
	CPUSet(ctx context.Context, name string) ([]int, error)
	// HostCPUs returns the number of CPUs of the host that runs the containers.
	HostCPUs(ctx context.Context) (int, error)
}

// Repairer runs podman commands. *podman.Runtime satisfies it.
type Repairer interface {
	Output(ctx context.Context, arguments ...string) (string, error)
}

// Config holds what a Scaler needs. Every field but Random and Logger is required.
type Config struct {
	Host       string
	Class      sizeclass.Class
	Image      string
	ScaleSetID int
	Jobs       Jobs
	Configs    Configs
	Runtime    Runtime
	Places     *capacity.Pool
	// IdleDelay is how long a runner may wait for its job before Scale stops it, when more run than are wanted. It is above zero.
	IdleDelay time.Duration
	// Repairer runs the repair when the class pauses. Nil skips the repair.
	Repairer Repairer
	// Now is the clock of the crash-loop breaker. Nil reads the system clock.
	Now func() time.Time
	// Random is the source of the runner name suffix. Nil reads from the system random generator.
	Random io.Reader
	// Logger receives one record per runner start, adoption, surplus stop and exit. Nil discards them.
	Logger *slog.Logger
}

// Scaler starts a runner container of one size class for each job assigned to its scale set.
// It stops a container only to drop the surplus of a previous run in Adopt, or a runner that waited
// longer than IdleDelay for a job while more run than are wanted: a runner exits after its one job.
type Scaler struct {
	config  Config
	logger  *slog.Logger
	running atomic.Int64
	// counted holds the runners counted in running, by name.
	countedMu sync.Mutex
	counted   map[string]*runner
	breaker   breaker
	// desired is the last TotalAssignedJobs seen. Scale is never called concurrently, so it needs no lock.
	desired int
}

// runner is what the scaler knows of a counted runner.
type runner struct {
	started time.Time
	// busy is true once GitHub reported a job started on the runner. An adopted runner is busy: its state is unknown.
	busy bool
	// stopping is true once Stop succeeded; the runner keeps its place until its exit.
	stopping bool
}

var _ listener.Scaler = (*Scaler)(nil)

// New returns a scaler, or an error naming the field that is missing or invalid.
func New(config Config) (*Scaler, error) {
	switch {
	case config.Host == "":
		return nil, errors.New("Host is missing")
	case config.Class.Name == "":
		return nil, errors.New("Class is missing")
	case config.Image == "":
		return nil, errors.New("Image is missing")
	case config.ScaleSetID < 1:
		return nil, fmt.Errorf("ScaleSetID is %d, want at least 1", config.ScaleSetID)
	case config.Jobs == nil:
		return nil, errors.New("Jobs is missing")
	case config.Configs == nil:
		return nil, errors.New("Configs is missing")
	case config.Runtime == nil:
		return nil, errors.New("Runtime is missing")
	case config.Places == nil:
		return nil, errors.New("Places is missing")
	case config.IdleDelay <= 0:
		return nil, fmt.Errorf("IdleDelay is %s, want above zero", config.IdleDelay)
	}
	if _, err := runnername.New(config.Host, config.Class.Name, zeroes{}); err != nil {
		return nil, fmt.Errorf("Host is invalid: %w", err)
	}
	logger := config.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Scaler{config: config, logger: logger, counted: map[string]*runner{}}, nil
}

// Running returns the number of runner containers started and not yet exited.
func (s *Scaler) Running() int {
	return int(s.running.Load())
}

// Scale acquires the jobs of the message and marks the runner of each started job busy.
// It then stops the runners that waited longer than IdleDelay for a job, while more run than are wanted,
// and starts runners until Running reaches the number of jobs assigned.
// A full size class ends the starting without an error: a later message starts the rest.
func (s *Scaler) Scale(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	if message != nil {
		if err := s.acquire(ctx, message); err != nil {
			return err
		}
		if message.Statistics != nil {
			s.desired = message.Statistics.TotalAssignedJobs
		}
		s.markBusy(message)
	}
	if err := s.stopIdle(ctx); err != nil {
		return err
	}
	for s.Running() < s.desired {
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

// markBusy marks the runner of each started job busy. A name that is not counted is ignored.
func (s *Scaler) markBusy(message *scaleset.RunnerScaleSetMessage) {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	for _, job := range message.JobStartedMessages {
		if job == nil {
			continue
		}
		if r, ok := s.counted[job.RunnerName]; ok {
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
	surplus := s.Running() - s.desired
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
		s.logger.Info("runner stopped as idle", slog.String("name", c.name), slog.String("class", string(s.config.Class.Name)), slog.Duration("idle", c.waited))
	}
	return errors.Join(failures...)
}

func (s *Scaler) acquire(ctx context.Context, message *scaleset.RunnerScaleSetMessage) error {
	if len(message.JobAvailableMessages) == 0 {
		return nil
	}
	requestIDs := make([]int64, 0, len(message.JobAvailableMessages))
	for _, job := range message.JobAvailableMessages {
		requestIDs = append(requestIDs, job.RunnerRequestID)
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
	cpus, release, err := s.config.Places.TryAcquire(class.Name)
	if errors.Is(err, capacity.ErrFull) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	name, err := runnername.New(s.config.Host, class.Name, s.config.Random)
	if err != nil {
		release()
		return false, fmt.Errorf("name a runner: %w", err)
	}
	exited, err := s.launch(ctx, name, cpus)
	if err != nil {
		release()
		return false, fmt.Errorf("start runner %s: %w", name, err)
	}
	s.track(ctx, "runner started", name, false, exited, release)
	return true, nil
}

func (s *Scaler) launch(ctx context.Context, name string, cpus []int) (<-chan struct{}, error) {
	config, err := s.config.Configs.GenerateJitRunnerConfig(ctx, &scaleset.RunnerScaleSetJitRunnerSetting{Name: name}, s.config.ScaleSetID)
	if err != nil {
		return nil, fmt.Errorf("generate the JIT configuration: %w", err)
	}
	if config == nil {
		return nil, errors.New("generate the JIT configuration: the service returned none")
	}
	invocation, err := containerspec.Build(containerspec.Request{
		Class:      s.config.Class,
		Image:      s.config.Image,
		RunnerName: name,
		CPUs:       cpus,
		JITConfig:  config.EncodedJITConfig,
	})
	if err != nil {
		return nil, fmt.Errorf("build the container invocation: %w", err)
	}
	exited, err := s.config.Runtime.Run(ctx, invocation)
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
// A runner started now is idle until a job starts on it; an adopted one is busy.
// An exit of a runner that took no job and that neither Stop nor the end of ctx caused is an early exit.
func (s *Scaler) track(ctx context.Context, event, name string, busy bool, exited <-chan struct{}, release func()) {
	s.countedMu.Lock()
	s.counted[name] = &runner{started: time.Now(), busy: busy}
	s.countedMu.Unlock()
	s.running.Add(1)
	s.logger.Info(event, slog.String("name", name), slog.String("class", string(s.config.Class.Name)))
	go func() {
		<-exited
		s.running.Add(-1)
		s.countedMu.Lock()
		r := s.counted[name]
		delete(s.counted, name)
		s.countedMu.Unlock()
		release()
		s.logger.Info("runner exited", slog.String("name", name), slog.String("class", string(s.config.Class.Name)))
		if r != nil && !r.busy && !r.stopping && ctx.Err() == nil {
			s.earlyExit(ctx, name)
		}
	}()
}

func (s *Scaler) isCounted(name string) bool {
	s.countedMu.Lock()
	defer s.countedMu.Unlock()
	_, ok := s.counted[name]
	return ok
}

// Adopt counts the containers of the size class left by a previous run, each holding a place until it exits.
// A container beyond the free places is stopped. A name already counted is skipped.
// A failure on one name does not keep the others from being adopted; the failures are returned together.
func (s *Scaler) Adopt(ctx context.Context) error {
	class := s.config.Class.Name
	names, err := s.config.Runtime.List(ctx, class)
	if err != nil {
		return fmt.Errorf("list the %s containers: %w", class, err)
	}
	var failures []error
	for _, name := range names {
		if s.isCounted(name) {
			continue
		}
		release, reason, err := s.adoptPlace(ctx, name)
		if err != nil {
			failures = append(failures, fmt.Errorf("adopt container %s: %w", name, err))
			continue
		}
		if release == nil {
			// The container cannot be adopted: it is surplus.
			if err := s.config.Runtime.Stop(ctx, name); err != nil {
				failures = append(failures, fmt.Errorf("stop surplus container %s: %w", name, err))
				continue
			}
			s.logger.Info("runner stopped", slog.String("name", name), slog.String("class", string(class)), slog.Any("reason", reason))
			continue
		}
		exited, err := s.config.Runtime.Wait(ctx, name)
		if err != nil {
			release()
			failures = append(failures, fmt.Errorf("wait for container %s: %w", name, err))
			continue
		}
		s.track(ctx, "runner adopted", name, true, exited, release)
	}
	return errors.Join(failures...)
}

// adoptPlace takes the place and the CPUs the container holds.
// It returns a nil release and the reason when the container cannot be adopted:
// its cpuset is unreadable or invalid, a CPU is held, or the class is full.
// A class the host does not serve is an error.
func (s *Scaler) adoptPlace(ctx context.Context, name string) (release func(), reason, err error) {
	class := s.config.Class.Name
	if _, err := s.config.Places.Free(class); err != nil {
		return nil, nil, err
	}
	cpus, err := s.config.Runtime.CPUSet(ctx, name)
	if err != nil {
		return nil, err, nil
	}
	_, release, err = s.config.Places.TryAcquireCPUs(class, cpus)
	if err != nil {
		return nil, err, nil
	}
	return release, nil, nil
}
