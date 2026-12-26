package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

func parseRun(args []string, stderr io.Writer) (string, error) {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "path of the JSON configuration file")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if flags.NArg() > 0 {
		return "", fmt.Errorf("run takes no argument, got %q", flags.Arg(0))
	}
	if *path == "" {
		return "", errors.New("run needs --config <path>")
	}
	return *path, nil
}

// run serves the classes of the configuration at path until ctx ends. level takes the log level of the configuration.
func run(ctx context.Context, path string, deps Dependencies, logger *slog.Logger, level *slog.LevelVar) error {
	defer logging.Recover(logger)
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	level.Set(cfg.LogLevel)
	logger.Info("scaler started", logging.Event(logging.EventScalerStarted), slog.Int(logging.AttributeClassCount, classCount(cfg)))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var registry *metrics.Registry
	if cfg.Metrics != nil {
		registry = deps.NewMetrics(metrics.Config{Version: deps.Version})
		listener, err := deps.ListenMetrics(cfg.Metrics.Listen)
		if err != nil {
			return fmt.Errorf("serve the metrics: %w", err)
		}
		endpoint := startEndpoint(registry, listener, cancel, logger)
		served := serveClasses(ctx, cfg, deps, logger, registry)
		// A failure of the endpoint cancels the classes: it is the cause of their end.
		if err := endpoint.stop(); err != nil {
			return err
		}
		if served != nil {
			return served
		}
	} else if err := serveClasses(ctx, cfg, deps, logger, registry); err != nil {
		return err
	}
	logger.Info("scaler stopped", logging.Event(logging.EventScalerStopped))
	return nil
}

// endpoint is the metrics endpoint of a run.
type endpoint struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
	err    error
}

// startEndpoint serves the registry on listener until stop. A failure of the endpoint cancels the run through stopRun.
func startEndpoint(registry *metrics.Registry, listener net.Listener, stopRun context.CancelFunc, logger *slog.Logger) *endpoint {
	ctx, cancel := context.WithCancel(context.Background())
	e := &endpoint{cancel: cancel, done: make(chan struct{})}
	logger.Info("serving the metrics", logging.Event(logging.EventMetricsServing))
	go func() {
		defer close(e.done)
		defer logging.Recover(logger)
		if err := registry.Serve(ctx, listener); err != nil {
			e.err = err
			stopRun()
		}
	}()
	return e
}

// stop ends the endpoint, waits for it and returns its failure. Later calls return the same failure.
func (e *endpoint) stop() error {
	e.once.Do(func() {
		e.cancel()
		<-e.done
	})
	return e.err
}

// serveClasses reads the key file once to refuse a bad key early, ensures the scale sets and serves every class until ctx ends or a class fails.
// registry is nil without a metrics object.
func serveClasses(ctx context.Context, cfg config.Config, deps Dependencies, logger *slog.Logger, registry *metrics.Registry) error {
	if err := readKey(cfg, deps); err != nil {
		return err
	}
	backends, err := newBackends(cfg, deps, logger, registry)
	if err != nil {
		return err
	}
	if err := placeBackends(backends, cfg, logger); err != nil {
		return err
	}
	classes := make([]runner.Class, 0, len(backends))
	for _, b := range backends {
		classes = append(classes, b.class)
	}
	client, err := newClient(cfg, deps, logger)
	if err != nil {
		return fmt.Errorf("create the GitHub client: %w", err)
	}
	sets, err := github.EnsureScaleSets(ctx, client, cfg.GroupOf, cfg.Host, cfg.Architecture, classes)
	if err != nil {
		return err
	}
	for _, b := range backends {
		set := sets[b.class.Name]
		if set.ReplacedLabels != nil {
			logger.Warn("scale set created again, because GitHub kept its labels after an update", logging.Event(logging.EventScaleSetReplaced),
				slog.String(logging.AttributeClass, string(b.class.Name)),
				slog.Int(logging.AttributeScaleSetID, set.ID),
				slog.String(logging.AttributeScaleSetLabels, strings.Join(set.Labels, ",")),
				slog.String(logging.AttributeReplacedLabels, strings.Join(set.ReplacedLabels, ",")))
		}
	}

	rec := &recovery{logger: logger, machineName: cfg.Podman.Machine}
	for _, b := range backends {
		if m, ok := b.runtime.(*podman.Machine); ok {
			rec.machine = m
			break
		}
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	done := make(chan struct{})
	origin := time.Now()
	clock := func() (time.Time, time.Duration) { now := time.Now(); return now.Round(0), now.Sub(origin) }
	stopKeeper, err := startImageKeeper(ctx, cfg, deps, logger, backends, rec.busy, clock)
	if err != nil {
		stopWatch()
		return err
	}
	defer stopKeeper()
	go func() {
		defer close(done)
		defer logging.Recover(logger)
		watchWake(watchCtx, clock,
			func(d time.Duration) {
				if err := rec.hostResumed(watchCtx, time.Now(), d); err != nil {
					logger.Error("wake recovery failed", logging.Event(logging.EventHostRecoveryFailed), logging.Error(err))
				}
			},
			func() {
				if err := rec.check(watchCtx); err != nil {
					logger.Error("wake recovery failed", logging.Event(logging.EventHostRecoveryFailed), logging.Error(err))
				}
			})
	}()
	defer func() { stopWatch(); <-done }()
	return serve(ctx, logger, backends, func(ctx context.Context, b backend) error {
		return serveClass(ctx, b, sets[b.class.Name], cfg, deps, client, logger, registry, rec)
	})
}

// placeBackends gives the container classes one allocator of the capacity, and the macos class a pool of its own.
func placeBackends(backends []backend, cfg config.Config, logger *slog.Logger) error {
	allocator, err := runner.NewAllocator(runner.AllocatorConfig{Capacity: cfg.Capacity, Classes: cfg.Classes, Logger: logger})
	if err != nil {
		return err
	}
	for i := range backends {
		b := &backends[i]
		if b.class.Backend == runner.BackendPodman {
			b.places, b.subscribe = allocator, allocator.Subscribe
			b.room = func() (running, free int) { return allocator.Room(b.class.Name) }
			continue
		}
		pool, err := runner.NewPool(map[runner.ClassName]int{b.class.Name: b.maximum})
		if err != nil {
			return err
		}
		b.places = pool
	}
	return nil
}

// newClient builds the GitHub client. It asks a provider that reads key_file again at each App token.
func newClient(cfg config.Config, deps Dependencies, logger *slog.Logger) (github.Client, error) {
	provider := credentials.NewFileJWTProvider(cfg.GitHubApp.ClientID, cfg.KeyFile, deps.ReadKeyFile, logger)
	return deps.NewClientWithJWTProvider(scaleset.ClientWithJWTProviderConfig{
		GitHubConfigURL: cfg.OrganizationURL,
		InstallationID:  cfg.GitHubApp.InstallationID,
		SystemInfo:      scaleset.SystemInfo{System: systemName, Version: deps.Version, Subsystem: "listener"},
	}, provider)
}

// readKey reads key_file, which fails the run at its start when the file is absent or holds no key.
func readKey(cfg config.Config, deps Dependencies) error {
	_, err := deps.ReadKeyFile(cfg.KeyFile)
	return err
}

// backend is how one class of the host runs its runners.
type backend struct {
	class runner.Class
	// maximum is the number of runners of the class at once: what the capacity holds of a container class alone,
	// or macos.max_runners.
	maximum int
	// places grants the runners of the class. subscribe, nil for the macos class, signals each change of the shared
	// budget, after which the class tries again to start the runners its jobs wait for.
	places    scaler.Places
	subscribe func() (<-chan struct{}, func())
	// room, nil for the macos class, returns the runners of the class that hold a part of the budget, and those that
	// still fit.
	room func() (running, free int)
	// image is what each runner starts from: a container image, or the local tart VM of the macos class.
	image   string
	runtime runner.Runtime
	// repairer is nil for the macos class: a pause of that class repairs nothing.
	repairer scaler.Repairer
}

// classCount is the number of classes the configuration serves, the macos class included.
func classCount(cfg config.Config) int {
	if cfg.MacOS == nil {
		return len(cfg.Classes)
	}
	return len(cfg.Classes) + 1
}

// newBackends returns the backend of each container class of the configuration, from the smallest to the largest,
// then the backend of the macos class when the configuration has one.
func newBackends(cfg config.Config, deps Dependencies, logger *slog.Logger, registry *metrics.Registry) ([]backend, error) {
	containers, err := newPodmanRuntime(cfg, deps, logger, registry)
	if err != nil {
		return nil, err
	}
	return backendsWithPodman(cfg, deps, logger, registry, containers)
}

func backendsWithPodman(cfg config.Config, deps Dependencies, logger *slog.Logger, registry *metrics.Registry, containers podmanParts) ([]backend, error) {
	var backends []backend
	for _, class := range runner.Classes() {
		if slices.Contains(cfg.Classes, class.Name) {
			backends = append(backends, backend{
				class: class, maximum: cfg.Capacity.Holds(class), image: cfg.Image,
				runtime: containers.runtime, repairer: containers.repairer,
			})
		}
	}
	if cfg.MacOS == nil {
		return backends, nil
	}
	vms, err := deps.NewTart(tart.Config{
		TartPath:    cfg.MacOS.TartPath,
		SSHPath:     cfg.MacOS.SSHPath,
		Image:       cfg.MacOS.Image,
		GuestUser:   cfg.MacOS.GuestUser,
		SSHKeyPath:  cfg.MacOS.SSHKeyPath,
		Host:        cfg.Host,
		BootTimeout: cfg.MacOS.BootTimeout,
	}, logger, registry)
	if err != nil {
		return nil, err
	}
	return append(backends, backend{class: runner.MacOS(), maximum: cfg.MacOS.MaxRunners, image: cfg.MacOS.Image, runtime: vms}), nil
}

// podmanParts is what the container classes share: the runtime and the repairer of the container storage.
type podmanParts struct {
	runtime  runner.Runtime
	repairer scaler.Repairer
}

// newPodmanRuntime returns the podman runtime, wrapped by the machine when the configuration names one,
// and the podman runtime itself as the repairer of the container storage.
func newPodmanRuntime(cfg config.Config, deps Dependencies, logger *slog.Logger, registry *metrics.Registry) (podmanParts, error) {
	runtime, err := deps.NewPodman(cfg.Podman.Path, cfg.Podman.Environment, logger, registry)
	if err != nil {
		return podmanParts{}, err
	}
	if cfg.Podman.Machine == "" {
		return podmanParts{runtime: runtime, repairer: runtime}, nil
	}
	nameMachine(runtime, cfg.Podman.Machine)
	wrapped, err := podman.NewMachine(cfg.Podman.Machine, cfg.Podman.MachineIdleDelay, runtime, runtime)
	if err != nil {
		return podmanParts{}, err
	}
	wrapped.Logger = logger
	wrapped.Metrics = registry
	wrapped.Processes = deps.HostProcesses
	return podmanParts{runtime: wrapped, repairer: runtime}, nil
}

// nameMachine tells the podman runtime the machine it runs in.
func nameMachine(runtime Podman, machine string) {
	if containers, ok := runtime.(*podman.Runtime); ok {
		containers.MachineName = machine
	}
}

// serve runs one goroutine per class, cancels the others on the first error, waits for all and returns that error.
// A cancellation error after the cancel is the stop, not a failure.
// A panic in a class is written as scaler.panicked and exits the process.
func serve(ctx context.Context, logger *slog.Logger, backends []backend, serveOne func(context.Context, backend) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	for _, b := range backends {
		wg.Go(func() {
			defer logging.Recover(logger)
			err := serveOne(ctx, b)
			if err == nil || (errors.Is(err, context.Canceled) && ctx.Err() != nil) {
				return
			}
			once.Do(func() {
				first = fmt.Errorf("size class %q: %w", b.class.Name, err)
				cancel()
			})
		})
	}
	wg.Wait()
	return first
}

// retireBudget bounds the retirement of the idle runners of a class at shutdown. It runs after the session close
// (5 seconds at most) and stays within the 20 seconds launchd waits for an agent to exit.
const retireBudget = 12 * time.Second

// serveClass runs the listener of one class. Its session closes after the listener returned, with a context that outlives the cancel.
// registry is nil without a metrics object.
func serveClass(ctx context.Context, b backend, set github.ScaleSet, cfg config.Config, deps Dependencies, client github.Client, logger *slog.Logger, registry *metrics.Registry, rec *recovery) error {
	class := b.class
	scaleSetID := set.ID
	session, err := client.MessageSessionClient(ctx, scaleSetID, cfg.Host)
	if err != nil {
		return fmt.Errorf("open the message session: %w", err)
	}
	var scale *scaler.Scaler
	defer func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := session.Close(shutdown); err != nil {
			registry.ListenerError(err)
			logger.Error("close the message session failed", logging.Event(logging.EventSessionCloseFailed),
				slog.String(logging.AttributeClass, string(class.Name)), logging.Error(err))
			return
		}
		if scale != nil && ctx.Err() != nil {
			// The retirement has a budget of its own: a slow session close does not leave an idle runner deregistered but running.
			retire, cancel := context.WithTimeout(context.WithoutCancel(ctx), retireBudget)
			defer cancel()
			scale.RetireIdle(retire)
		}
	}()
	maximum := b.maximum
	polls := session
	if b.room != nil {
		changed, unsubscribe := b.subscribe()
		defer unsubscribe()
		polls = github.AnnounceRoom(session, b.room, changed)
	}
	listening, err := deps.NewListener(polls, listener.Config{
		ScaleSetID: scaleSetID,
		MaxRunners: maximum,
		Logger: github.QuietPolls(logger.With(logging.Event(logging.EventListenerMessage),
			slog.String(logging.AttributeClass, string(class.Name)),
			slog.Int(logging.AttributeScaleSetID, scaleSetID))).WithGroup("listener"),
	})
	if err != nil {
		return fmt.Errorf("create the listener: %w", err)
	}
	registrations, err := github.NewRegistrations(client, scaleSetID)
	if err != nil {
		return err
	}
	scale, err = scaler.New(scaler.Config{
		Host:          cfg.Host,
		Class:         class,
		Image:         b.image,
		Jobs:          session,
		Registrations: registrations,
		Runtime:       b.runtime,
		Repairer:      b.repairer,
		Metrics:       registry,
		Places:        b.places,
		IdleDelay:     cfg.RunnerIdleDelay,
		Logger:        logger,
		Online:        func(started time.Time) { rec.online(string(class.Name), started) },
	})
	if err != nil {
		return err
	}
	registry.SetMaxRunners(class.Name, maximum)
	registry.AddClass(class.Name, scale)
	if err := scale.Adopt(ctx); err != nil {
		return err
	}
	_, machineClass := b.runtime.(*podman.Machine)
	if err := rec.add(ctx, string(class.Name), scale, machineClass); err != nil {
		return err
	}
	defer rec.remove(scale)
	listenCtx, stopListening := context.WithCancelCause(ctx)
	defer stopListening(nil)
	if b.subscribe != nil {
		defer wakeOnChange(listenCtx, scale, b.subscribe, stopListening, logger)()
	}
	logger.Info("serving the scale set", logging.Event(logging.EventScaleSetServing),
		slog.String(logging.AttributeClass, string(class.Name)),
		slog.Int(logging.AttributeScaleSetID, scaleSetID),
		slog.String(logging.AttributeScaleSetLabels, strings.Join(set.Labels, ",")),
		slog.Int(logging.AttributeScaleSetMaxRunners, maximum))
	err = listening.Run(listenCtx, github.Messages{Scaler: scale})
	if cause := context.Cause(listenCtx); ctx.Err() == nil && cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

// wakeOnChange reconciles the scaler at each signal of subscribe until ctx ends, so that a job of the class starts
// as soon as the shared budget allows it, without a message of its own scale set. A failed wake ends the class
// through fail, as a failed message does. It returns the function that stops it and waits for its end.
func wakeOnChange(ctx context.Context, scale *scaler.Scaler, subscribe func() (<-chan struct{}, func()), fail context.CancelCauseFunc, logger *slog.Logger) func() {
	wakes, unsubscribe := subscribe()
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer logging.Recover(logger)
		for {
			select {
			case <-ctx.Done():
				return
			case <-wakes:
				if err := scale.Wake(ctx); err != nil && ctx.Err() == nil {
					fail(fmt.Errorf("start the runners after a change of the capacity: %w", err))
					return
				}
			}
		}
	}()
	return func() {
		stop()
		<-done
		unsubscribe()
	}
}
