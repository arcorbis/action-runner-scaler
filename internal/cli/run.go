package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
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

func run(ctx context.Context, path string, deps Dependencies, logger *slog.Logger) error {
	defer logging.Recover(logger)
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	logger.Info("scaler started", logging.Event(logging.EventScalerStarted), slog.Int(logging.AttributeClassCount, classCount(cfg)))
	token, err := deps.LoadToken(cfg.BootstrapTokenPath)
	if err != nil {
		return err
	}
	key, err := deps.FetchKey(ctx, cfg.Bitwarden.BwsPath, token, cfg.Bitwarden.SecretID)
	if err != nil {
		return err
	}
	backends, err := newBackends(cfg, deps, logger)
	if err != nil {
		return err
	}
	limits := make(map[runner.ClassName]int, len(backends))
	classes := make([]runner.Class, 0, len(backends))
	for _, b := range backends {
		limits[b.class.Name] = b.maximum
		classes = append(classes, b.class)
	}
	pool, err := runner.NewPool(limits)
	if err != nil {
		return err
	}
	client, err := deps.NewClient(scaleset.ClientWithGitHubAppConfig{
		GitHubConfigURL: cfg.OrganizationURL,
		GitHubAppAuth: scaleset.GitHubAppAuth{
			ClientID:       cfg.GitHubApp.ClientID,
			InstallationID: cfg.GitHubApp.InstallationID,
			PrivateKey:     key.Reveal(),
		},
		SystemInfo: scaleset.SystemInfo{System: systemName, Version: deps.Version, Subsystem: "listener"},
	})
	if err != nil {
		return fmt.Errorf("create the GitHub client: %w", err)
	}
	sets, err := github.EnsureScaleSets(ctx, client, cfg.RunnerGroup, cfg.Host, cfg.Architecture, classes)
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
	err = serve(ctx, logger, backends, func(ctx context.Context, b backend) error {
		return serveClass(ctx, b, sets[b.class.Name], cfg, deps, client, pool, logger)
	})
	if err != nil {
		return err
	}
	logger.Info("scaler stopped", logging.Event(logging.EventScalerStopped))
	return nil
}

// backend is how one class of the host runs its runners.
type backend struct {
	class runner.Class
	// maximum is the number of runners of the class at once.
	maximum int
	// image is what each runner starts from: a container image, or the local tart VM of the macos class.
	image   string
	runtime runner.Runtime
	// repairer is nil for the macos class: a pause of that class repairs nothing.
	repairer scaler.Repairer
	// machine reads the load of the podman machine for the summaries. Nil without a machine, and for the macos class.
	machine scaler.Machine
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
func newBackends(cfg config.Config, deps Dependencies, logger *slog.Logger) ([]backend, error) {
	containers, err := newPodmanRuntime(cfg, deps, logger)
	if err != nil {
		return nil, err
	}
	var backends []backend
	for _, class := range runner.Classes() {
		if maximum, ok := cfg.Classes[class.Name]; ok {
			backends = append(backends, backend{
				class: class, maximum: maximum, image: cfg.Image,
				runtime: containers.runtime, repairer: containers.repairer, machine: containers.machine,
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
	}, logger)
	if err != nil {
		return nil, err
	}
	return append(backends, backend{class: runner.MacOS(), maximum: cfg.MacOS.MaxRunners, image: cfg.MacOS.Image, runtime: vms}), nil
}

// podmanParts is what the container classes share: the runtime, the repairer of the container storage, and the
// reader of the machine's load.
type podmanParts struct {
	runtime  runner.Runtime
	repairer scaler.Repairer
	// machine is nil when the configuration names no podman machine.
	machine scaler.Machine
}

// newPodmanRuntime returns the podman runtime, wrapped by the machine when the configuration names one,
// the podman runtime itself as the repairer of the container storage, and the machine as the reader of its load.
func newPodmanRuntime(cfg config.Config, deps Dependencies, logger *slog.Logger) (podmanParts, error) {
	runtime, err := deps.NewPodman(cfg.Podman.Path, cfg.Podman.Environment, logger)
	if err != nil {
		return podmanParts{}, err
	}
	if cfg.Podman.Machine == "" {
		return podmanParts{runtime: runtime, repairer: runtime}, nil
	}
	wrapped, err := podman.NewMachine(cfg.Podman.Machine, cfg.Podman.MachineIdleDelay, runtime, runtime)
	if err != nil {
		return podmanParts{}, err
	}
	wrapped.Logger = logger
	return podmanParts{runtime: wrapped, repairer: runtime, machine: wrapped}, nil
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

// serveClass runs the listener of one class. Its session closes after the listener returned, with a context that outlives the cancel.
func serveClass(ctx context.Context, b backend, set github.ScaleSet, cfg config.Config, deps Dependencies, client github.Client, pool *runner.Pool, logger *slog.Logger) error {
	class := b.class
	scaleSetID := set.ID
	session, err := client.MessageSessionClient(ctx, scaleSetID, cfg.Host)
	if err != nil {
		return fmt.Errorf("open the message session: %w", err)
	}
	defer func() {
		if err := session.Close(context.WithoutCancel(ctx)); err != nil {
			logger.Error("close the message session failed", logging.Event(logging.EventSessionCloseFailed),
				slog.String(logging.AttributeClass, string(class.Name)), logging.Error(err))
		}
	}()
	maximum := b.maximum
	listening, err := deps.NewListener(session, listener.Config{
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
	scale, err := scaler.New(scaler.Config{
		Host:          cfg.Host,
		Class:         class,
		Image:         b.image,
		Jobs:          session,
		Registrations: registrations,
		Runtime:       b.runtime,
		Repairer:      b.repairer,
		Machine:       b.machine,
		Places:        pool,
		IdleDelay:     cfg.RunnerIdleDelay,
		Logger:        logger,
	})
	if err != nil {
		return err
	}
	if err := scale.Adopt(ctx); err != nil {
		return err
	}
	summaries, stopSummaries := context.WithCancel(ctx)
	defer stopSummaries()
	go scale.Summarize(summaries)
	logger.Info("serving the scale set", logging.Event(logging.EventScaleSetServing),
		slog.String(logging.AttributeClass, string(class.Name)),
		slog.Int(logging.AttributeScaleSetID, scaleSetID),
		slog.String(logging.AttributeScaleSetLabels, strings.Join(set.Labels, ",")),
		slog.Int(logging.AttributeScaleSetMaxRunners, maximum))
	return listening.Run(ctx, github.Messages{Scaler: scale})
}
