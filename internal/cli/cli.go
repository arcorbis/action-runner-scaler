package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/sigstore/sigstore-go/pkg/root"

	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/metrics"
	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"github.com/arcorbis/action-runner-scaler/internal/service"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

const systemName = "action-runner-scaler"

// Podman is the container runtime, the podman command and the repair of its storage. *podman.Runtime satisfies all three.
type Podman interface {
	runner.Runtime
	podman.Commands
	scaler.Repairer
}

// Dependencies holds the constructors of everything outside the process, so that a test injects fakes.
type Dependencies struct {
	// NewClientWithJWTProvider builds the client of a run, which signs through the provider.
	NewClientWithJWTProvider func(config scaleset.ClientWithJWTProviderConfig, provider scaleset.JWTProvider) (github.Client, error)
	NewListener              func(session github.Session, config listener.Config) (github.Listener, error)
	// NewPodman builds the container runtime, which counts its failures in recorder.
	NewPodman func(path string, environment []string, logger *slog.Logger, recorder podman.Recorder) (Podman, error)
	// NewTart builds the runtime of the macos class from a configuration without Commands. It counts its failures in recorder.
	NewTart func(config tart.Config, logger *slog.Logger, recorder tart.Recorder) (runner.Runtime, error)
	// NewMetrics builds the registry of the metrics of a run whose configuration has a metrics object.
	NewMetrics func(config metrics.Config) *metrics.Registry
	// ListenMetrics opens the listener of the metrics endpoint.
	ListenMetrics func(address string) (net.Listener, error)
	// ReadKeyFile reads the App key from the file of the key_file field.
	ReadKeyFile func(path string) (credentials.Key, error)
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
	Provenance service.Provenance
	// HostProcesses finds and ends the network helpers of an earlier start of the Podman machine. Nil leaves them.
	HostProcesses podman.Processes
	// RunCommand runs a command to completion and fails on a non-zero exit.
	RunCommand func(ctx context.Context, name string, args ...string) error
	// LookupEnv reads a variable of the environment of the process, such as OTEL_RESOURCE_ATTRIBUTES.
	LookupEnv func(name string) (string, bool)
	// Sleep waits for d or until ctx is done. Tests set it to a fake.
	Sleep func(ctx context.Context, d time.Duration) error
	// Getpid returns the process ID.
	Getpid func() int
	// Version is printed by the version command and names the service version in the log lines.
	Version string
	// Stdout receives the output of the version, install and update commands.
	Stdout io.Writer
}

// DefaultDependencies returns the constructors that reach GitHub, podman and the file system of the current user.
func DefaultDependencies() Dependencies {
	return Dependencies{
		NewClientWithJWTProvider: github.NewClientWithJWTProvider,
		NewListener:              github.NewListener,
		NewPodman: func(path string, environment []string, logger *slog.Logger, recorder podman.Recorder) (Podman, error) {
			runtime, err := podman.New(path, environment)
			if err != nil {
				return nil, err
			}
			runtime.Logger = logger
			runtime.Metrics = recorder
			return runtime, nil
		},
		NewTart:       newTart,
		NewMetrics:    metrics.New,
		ListenMetrics: metrics.Listen,
		ReadKeyFile:   credentials.ReadKeyFile,
		Executable:    os.Executable,
		EvalSymlinks:  filepath.EvalSymlinks,
		UserHomeDir:   os.UserHomeDir,
		LookupEnv:     os.LookupEnv,
		Getpid:        os.Getpid,
		GOOS:          runtime.GOOS,
		GOARCH:        runtime.GOARCH,
		HTTPClient:    &http.Client{Timeout: 10 * time.Minute},
		APIBase:       "https://api.github.com",
		TrustedMaterial: func() (root.TrustedMaterial, error) {
			cache, err := service.DefaultCacheDir()
			if err != nil {
				return nil, err
			}
			return service.TrustedRoot(cache)()
		},
		RunCommand: func(ctx context.Context, name string, args ...string) error {
			return exec.CommandContext(ctx, name, args...).Run()
		},
		Getuid:        os.Getuid,
		Sleep:         sleep,
		HostProcesses: podman.HostProcesses{},
		Version:       "dev",
	}
}

// sleep waits for d or until ctx is done, and returns the error of ctx in that case.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// newTart returns a tart runtime whose programs run with the home directory of the current user and nothing else
// of the environment: tart keeps its VMs under that directory.
func newTart(config tart.Config, logger *slog.Logger, recorder tart.Recorder) (runner.Runtime, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	config.Commands = tart.System{Environment: []string{"HOME=" + home}}
	runtime, err := tart.New(config)
	if err != nil {
		return nil, err
	}
	runtime.Logger = logger
	runtime.Metrics = recorder
	return runtime, nil
}

// ErrReported marks an error that run already wrote as a scaler.failed line: it is written nowhere else.
var ErrReported = errors.New("reported in the log")

// Main runs the command line and returns the exit code of the process: 0, or 1 after an error.
// The error of run is a scaler.failed line of the log; the error of any other command is one line of plain text.
func Main(ctx context.Context, args []string, deps Dependencies, stderr io.Writer) int {
	err := Run(ctx, args, deps, stderr)
	if err == nil {
		return 0
	}
	if !errors.Is(err, ErrReported) {
		fmt.Fprintln(stderr, systemName+":", err)
	}
	return 1
}

// Run executes the command line: `run --config <path>`, `install --config <path> [--force]`, `start`, `restart`, `update [--version vX.Y.Z] [--no-restart]`, `stop --config <path> --force`, `kill-all --config <path> --force`, or `version`. Logs go to stderr as JSON.
// run returns nil once a cancel of ctx stopped every class, and otherwise the first error of a class, wrapped in ErrReported once logged.
func Run(ctx context.Context, args []string, deps Dependencies, stderr io.Writer) error {
	const usage = "want run --config <path>, install --config <path> [--force], start, restart, update [--version vX.Y.Z] [--no-restart], stop --config <path> --force, kill-all --config <path> --force, or version"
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
	case "start", "restart":
		control := startService
		if args[0] == "restart" {
			control = restartService
		}
		err := control(ctx, args[1:], deps, stderr)
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	case "kill-all", "stop":
		err := killAll(ctx, args[0], args[1:], deps, stderr)
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	case "run":
		path, err := parseRun(args[1:], stderr)
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		if err != nil {
			return err
		}
		resource, err := logging.NewResource(logging.ResourceConfig{Version: deps.Version, LookupEnv: deps.LookupEnv, PID: deps.Getpid()})
		if err != nil {
			return err
		}
		level := new(slog.LevelVar)
		logger := slog.New(logging.NewHandler(stderr, resource, level))
		if err := run(ctx, path, deps, logger, level); err != nil {
			logger.Log(context.WithoutCancel(ctx), logging.LevelFatal, "scaler failed", logging.Event(logging.EventScalerFailed), logging.Error(err))
			return fmt.Errorf("%w: %w", ErrReported, err)
		}
		return nil
	}
	return fmt.Errorf("unknown command %q: %s", args[0], usage)
}
