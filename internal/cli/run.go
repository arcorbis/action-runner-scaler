package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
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
	logger.Info("scaler started", logging.Event(logging.EventScalerStarted), slog.Int(logging.AttributeClassCount, len(cfg.Classes)))
	token, err := deps.LoadToken(cfg.BootstrapTokenPath)
	if err != nil {
		return err
	}
	key, err := deps.FetchKey(ctx, cfg.Bitwarden.BwsPath, token, cfg.Bitwarden.SecretID)
	if err != nil {
		return err
	}
	pool, err := runner.NewPool(cfg.Classes)
	if err != nil {
		return err
	}
	runtime, repairer, err := newRuntime(cfg, deps, logger)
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
	classes := servedClasses(cfg)
	ids, err := github.EnsureScaleSets(ctx, client, cfg.RunnerGroup, cfg.Host, cfg.Architecture, classes)
	if err != nil {
		return err
	}
	err = serve(ctx, logger, classes, func(ctx context.Context, class runner.Class) error {
		return serveClass(ctx, class, ids[class.Name], cfg, deps, client, pool, runtime, repairer, logger)
	})
	if err != nil {
		return err
	}
	logger.Info("scaler stopped", logging.Event(logging.EventScalerStopped))
	return nil
}

// newRuntime returns the podman runtime, wrapped by the machine when the configuration names one,
// and the podman runtime itself as the repairer of the container storage.
func newRuntime(cfg config.Config, deps Dependencies, logger *slog.Logger) (runner.Runtime, scaler.Repairer, error) {
	runtime, err := deps.NewPodman(cfg.Podman.Path, cfg.Podman.Environment, logger)
	if err != nil {
		return nil, nil, err
	}
	if cfg.Podman.Machine == "" {
		return runtime, runtime, nil
	}
	wrapped, err := podman.NewMachine(cfg.Podman.Machine, cfg.Podman.MachineIdleDelay, runtime, runtime)
	if err != nil {
		return nil, nil, err
	}
	wrapped.Logger = logger
	return wrapped, runtime, nil
}

// servedClasses returns the classes of the configuration, from the smallest to the largest.
func servedClasses(cfg config.Config) []runner.Class {
	var classes []runner.Class
	for _, class := range runner.Classes() {
		if _, ok := cfg.Classes[class.Name]; ok {
			classes = append(classes, class)
		}
	}
	return classes
}

// serve runs one goroutine per class, cancels the others on the first error, waits for all and returns that error.
// A cancellation error after the cancel is the stop, not a failure.
// A panic in a class is written as scaler.panicked and exits the process.
func serve(ctx context.Context, logger *slog.Logger, classes []runner.Class, serveOne func(context.Context, runner.Class) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	for _, class := range classes {
		wg.Go(func() {
			defer logging.Recover(logger)
			err := serveOne(ctx, class)
			if err == nil || (errors.Is(err, context.Canceled) && ctx.Err() != nil) {
				return
			}
			once.Do(func() {
				first = fmt.Errorf("size class %q: %w", class.Name, err)
				cancel()
			})
		})
	}
	wg.Wait()
	return first
}

// serveClass runs the listener of one class. Its session closes after the listener returned, with a context that outlives the cancel.
func serveClass(ctx context.Context, class runner.Class, scaleSetID int, cfg config.Config, deps Dependencies, client github.Client, pool *runner.Pool, runtime runner.Runtime, repairer scaler.Repairer, logger *slog.Logger) error {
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
	maximum := cfg.Classes[class.Name]
	listening, err := deps.NewListener(session, listener.Config{
		ScaleSetID: scaleSetID,
		MaxRunners: maximum,
		Logger:     logger.With(logging.Event(logging.EventListenerMessage)).WithGroup("listener"),
	})
	if err != nil {
		return fmt.Errorf("create the listener: %w", err)
	}
	configs, err := github.NewJITConfigs(client, scaleSetID)
	if err != nil {
		return err
	}
	scale, err := scaler.New(scaler.Config{
		Host:      cfg.Host,
		Class:     class,
		Image:     cfg.Image,
		Jobs:      session,
		Configs:   configs,
		Runtime:   runtime,
		Repairer:  repairer,
		Places:    pool,
		IdleDelay: cfg.RunnerIdleDelay,
		Logger:    logger,
	})
	if err != nil {
		return err
	}
	if err := scale.Adopt(ctx); err != nil {
		return err
	}
	logger.Info("serving the scale set", logging.Event(logging.EventScaleSetServing),
		slog.String(logging.AttributeClass, string(class.Name)),
		slog.Int(logging.AttributeScaleSetID, scaleSetID),
		slog.Int(logging.AttributeScaleSetMaxRunners, maximum))
	return listening.Run(ctx, github.Messages{Scaler: scale})
}
