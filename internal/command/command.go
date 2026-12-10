package command

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/sigstore/sigstore-go/pkg/root"

	"github.com/arcorbis/action-runner-scaler/internal/bootstrap"
	"github.com/arcorbis/action-runner-scaler/internal/capacity"
	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/machine"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"github.com/arcorbis/action-runner-scaler/internal/scalesets"
	"github.com/arcorbis/action-runner-scaler/internal/secrets"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
	"github.com/arcorbis/action-runner-scaler/internal/update"
)

const systemName = "action-runner-scaler"

// Session is the message session of one scale set. *scaleset.MessageSessionClient satisfies it.
type Session interface {
	listener.Client
	Close(ctx context.Context) error
}

// Client manages scale sets, issues JIT configurations and opens message sessions.
type Client interface {
	scalesets.Client
	scaler.Configs
	// MessageSessionClient opens the message session of a scale set for the owner.
	MessageSessionClient(ctx context.Context, scaleSetID int, owner string) (Session, error)
}

// Listener polls the messages of a scale set until its context ends. *listener.Listener satisfies it.
type Listener interface {
	Run(ctx context.Context, scaler listener.Scaler) error
}

// Podman is the container runtime and the podman command. *podman.Runtime satisfies both.
type Podman interface {
	scaler.Runtime
	machine.Commands
}

// Dependencies holds the constructors of everything outside the process, so that a test injects fakes.
type Dependencies struct {
	NewClient   func(config scaleset.ClientWithGitHubAppConfig) (Client, error)
	NewListener func(session Session, config listener.Config) (Listener, error)
	NewPodman   func(path string, environment []string, logger *slog.Logger) (Podman, error)
	FetchKey    func(ctx context.Context, bwsPath string, token bootstrap.Token, secretID string) (secrets.Key, error)
	LoadToken   func(path string) (bootstrap.Token, error)
	// Executable returns the path of the current executable.
	Executable func() (string, error)
	// EvalSymlinks resolves the executable path.
	EvalSymlinks func(path string) (string, error)
	// UserHomeDir returns the current user's home directory.
	UserHomeDir func() (string, error)
	// GOOS names the operating system.
	GOOS string
	// Getuid returns the current user's numeric ID.
	Getuid func() int
	// GOARCH names the processor architecture.
	GOARCH string
	// HTTPClient performs the requests of the update command.
	HTTPClient *http.Client
	// APIBase is the GitHub API root used by the update command, without a final slash.
	APIBase string
	// TrustedMaterial loads the Sigstore trusted material that verifies the provenance of a release.
	TrustedMaterial func() (root.TrustedMaterial, error)
	// Provenance replaces the Sigstore verification built from HTTPClient, APIBase and TrustedMaterial. Tests set it.
	Provenance update.Provenance
	// RunCommand runs a command to completion and fails on a non-zero exit.
	RunCommand func(ctx context.Context, name string, args ...string) error
	// Version is printed by the version command.
	Version string
	// Stdout receives the output of the version, install and update commands.
	Stdout io.Writer
}

// DefaultDependencies returns the constructors that reach GitHub, Bitwarden, podman and the file system of the current user.
func DefaultDependencies() Dependencies {
	return Dependencies{
		NewClient: func(config scaleset.ClientWithGitHubAppConfig) (Client, error) {
			httpClient := newHTTPClient(scaleset.HTTPClientConfig{})
			client, err := scaleset.NewClientWithGitHubApp(config, scaleset.WithHTTPClient(httpClient))
			if err != nil {
				return nil, err
			}
			return sessionOpener{client}, nil
		},
		NewListener: func(session Session, config listener.Config) (Listener, error) {
			return listener.New(session, config)
		},
		NewPodman: func(path string, environment []string, logger *slog.Logger) (Podman, error) {
			runtime, err := podman.New(path, environment)
			if err != nil {
				return nil, err
			}
			runtime.Logger = logger
			return runtime, nil
		},
		FetchKey:     secrets.Fetch,
		LoadToken:    bootstrap.Load,
		Executable:   os.Executable,
		EvalSymlinks: filepath.EvalSymlinks,
		UserHomeDir:  os.UserHomeDir,
		GOOS:         runtime.GOOS,
		GOARCH:       runtime.GOARCH,
		HTTPClient:   &http.Client{Timeout: 10 * time.Minute},
		APIBase:      "https://api.github.com",
		TrustedMaterial: func() (root.TrustedMaterial, error) {
			cache, err := update.DefaultCacheDir()
			if err != nil {
				return nil, err
			}
			return update.TrustedRoot(cache)()
		},
		RunCommand: func(ctx context.Context, name string, args ...string) error {
			return exec.CommandContext(ctx, name, args...).Run()
		},
		Getuid:  os.Getuid,
		Version: "dev",
	}
}

// newHTTPClient builds the scaleset HTTP client with Go's default TLS groups.
func newHTTPClient(config scaleset.HTTPClientConfig) *http.Client {
	return scaleset.NewHTTPClient(config)
}

// sessionOpener returns the session of the client as a Session.
type sessionOpener struct {
	*scaleset.Client
}

func (s sessionOpener) MessageSessionClient(ctx context.Context, scaleSetID int, owner string) (Session, error) {
	session, err := s.Client.MessageSessionClient(ctx, scaleSetID, owner)
	if err != nil {
		return nil, err
	}
	return session, nil
}

// Run executes the command line: `run --config <path>`, `install --config <path> [--force]`, `update [--version vX.Y.Z] [--no-restart]` or `version`. Logs go to stderr as JSON.
// run returns nil once a cancel of ctx stopped every class, and the first error of a class otherwise.
func Run(ctx context.Context, args []string, deps Dependencies, stderr io.Writer) error {
	const usage = "want run --config <path>, install --config <path> [--force], update [--version vX.Y.Z] [--no-restart], or version"
	if len(args) == 0 {
		return errors.New("missing command: " + usage)
	}
	switch args[0] {
	case "version":
		if len(args) > 1 {
			return fmt.Errorf("version takes no argument, got %q", args[1])
		}
		_, err := fmt.Fprintln(deps.Stdout, deps.Version)
		return err
	case "install":
		return installService(args[1:], deps, stderr)
	case "update":
		return updateService(ctx, args[1:], deps, stderr)
	case "run":
		path, err := parseRun(args[1:], stderr)
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		if err != nil {
			return err
		}
		return run(ctx, path, deps, slog.New(slog.NewJSONHandler(stderr, nil)))
	}
	return fmt.Errorf("unknown command %q: %s", args[0], usage)
}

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
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	token, err := deps.LoadToken(cfg.BootstrapTokenPath)
	if err != nil {
		return err
	}
	key, err := deps.FetchKey(ctx, cfg.Bitwarden.BwsPath, token, cfg.Bitwarden.SecretID)
	if err != nil {
		return err
	}
	runtime, repairer, err := newRuntime(cfg, deps, logger)
	if err != nil {
		return err
	}
	// The machine starts for this call, so the CPU count is the one the containers see.
	hostCPUs, err := runtime.HostCPUs(ctx)
	if err != nil {
		return err
	}
	pool, err := capacity.New(cfg.Classes, hostCPUs)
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
	ids, err := scalesets.Ensure(ctx, client, cfg.RunnerGroup, cfg.Host, cfg.Architecture, classes)
	if err != nil {
		return err
	}
	return serve(ctx, classes, func(ctx context.Context, class sizeclass.Class) error {
		return serveClass(ctx, class, ids[class.Name], cfg, deps, client, pool, runtime, repairer, logger)
	})
}

// newRuntime returns the podman runtime, wrapped by the machine when the configuration names one,
// and the podman command that repairs the container storage.
func newRuntime(cfg config.Config, deps Dependencies, logger *slog.Logger) (scaler.Runtime, scaler.Repairer, error) {
	runtime, err := deps.NewPodman(cfg.Podman.Path, cfg.Podman.Environment, logger)
	if err != nil {
		return nil, nil, err
	}
	if cfg.Podman.Machine == "" {
		return runtime, runtime, nil
	}
	wrapped, err := machine.New(cfg.Podman.Machine, cfg.Podman.MachineIdleDelay, runtime, runtime)
	if err != nil {
		return nil, nil, err
	}
	wrapped.Logger = logger
	return wrapped, runtime, nil
}

// servedClasses returns the classes of the configuration, from the smallest to the largest.
func servedClasses(cfg config.Config) []sizeclass.Class {
	var classes []sizeclass.Class
	for _, class := range sizeclass.All() {
		if _, ok := cfg.Classes[class.Name]; ok {
			classes = append(classes, class)
		}
	}
	return classes
}

// serve runs one goroutine per class, cancels the others on the first error, waits for all and returns that error.
// A cancellation error after the cancel is the stop, not a failure.
func serve(ctx context.Context, classes []sizeclass.Class, serveOne func(context.Context, sizeclass.Class) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	for _, class := range classes {
		wg.Go(func() {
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
func serveClass(ctx context.Context, class sizeclass.Class, scaleSetID int, cfg config.Config, deps Dependencies, client Client, pool *capacity.Pool, runtime scaler.Runtime, repairer scaler.Repairer, logger *slog.Logger) error {
	session, err := client.MessageSessionClient(ctx, scaleSetID, cfg.Host)
	if err != nil {
		return fmt.Errorf("open the message session: %w", err)
	}
	defer func() {
		if err := session.Close(context.WithoutCancel(ctx)); err != nil {
			logger.Error("close the message session failed", slog.String("class", string(class.Name)), slog.Any("error", err))
		}
	}()
	maximum := cfg.Classes[class.Name]
	listening, err := deps.NewListener(session, listener.Config{
		ScaleSetID: scaleSetID,
		MaxRunners: maximum,
		Logger:     logger.WithGroup("listener"),
	})
	if err != nil {
		return fmt.Errorf("create the listener: %w", err)
	}
	scale, err := scaler.New(scaler.Config{
		Host:       cfg.Host,
		Class:      class,
		Image:      cfg.Image,
		ScaleSetID: scaleSetID,
		Jobs:       session,
		Configs:    client,
		Runtime:    runtime,
		Repairer:   repairer,
		Places:     pool,
		IdleDelay:  cfg.RunnerIdleDelay,
		Logger:     logger,
	})
	if err != nil {
		return err
	}
	if err := scale.Adopt(ctx); err != nil {
		return err
	}
	logger.Info("serving the scale set", slog.String("class", string(class.Name)), slog.Int("scaleSetID", scaleSetID), slog.Int("maxRunners", maximum))
	return listening.Run(ctx, scale)
}
