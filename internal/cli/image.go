package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/macimage"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

const (
	// inputsTimeout bounds the reads of one set of inputs.
	inputsTimeout = time.Minute
	// minBuildCPUs is the least number of CPUs of a VM of a build.
	minBuildCPUs = 2
)

// startImageKeeper repairs the image, then keeps it until ctx ends. It returns the function that stops the keeper and
// waits for it. A configuration without macos.image_keeper keeps nothing.
func startImageKeeper(ctx context.Context, cfg config.Config, deps Dependencies, logger *slog.Logger, backends []backend,
	busy func() int, clock func() (time.Time, time.Duration)) (stop func(), err error) {
	if cfg.MacOS == nil || cfg.MacOS.ImageKeeper == nil {
		return func() {}, nil
	}
	settings := cfg.MacOS.ImageKeeper
	class := runner.MacOS().Name
	index := slices.IndexFunc(backends, func(b backend) bool { return b.class.Name == class })
	if index < 0 {
		return nil, errors.New("the image keeper needs the macos class")
	}
	macos := backends[index]
	vms, ok := macos.runtime.(*tart.Runtime)
	if !ok {
		return nil, errors.New("the image keeper needs the tart runtime")
	}
	builder, err := tart.NewBuilder(vms, settings.XcodePath, max(minBuildCPUs, runtime.NumCPU()/2))
	if err != nil {
		return nil, err
	}
	home, err := deps.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate the home directory: %w", err)
	}
	recipe := github.RepositoryFile{
		Client: deps.HTTPClient, APIBase: deps.APIBase,
		Tokens:         credentials.NewFileJWTProvider(cfg.GitHubApp.ClientID, cfg.KeyFile, deps.ReadKeyFile, logger),
		InstallationID: cfg.GitHubApp.InstallationID,
		Repository:     settings.RecipeRepository, Path: settings.RecipePath,
	}
	keeper, err := macimage.New(macimage.Config{
		Images: builder,
		Inputs: func(ctx context.Context) (tart.ImageInputs, error) {
			return imageInputs(ctx, recipe, builder)
		},
		Busy:      busy,
		FreeBytes: func() (uint64, error) { return macimage.FreeBytes(home) },
		// A host runs two macOS VMs at most. With two runner places, a build takes one.
		Reserve: func() (func(), error) {
			if cfg.MacOS.MaxRunners < 2 {
				return func() {}, nil
			}
			return macos.places.TryAcquire(class)
		},
		StatePath: filepath.Join(home, ".local", "state", systemName, "macos-image.json"),
		Logger:    logger,
		Clock:     clock,
	})
	if err != nil {
		return nil, err
	}
	keeper.Recover(ctx)
	keeperCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer logging.Recover(logger)
		keeper.Run(keeperCtx)
	}()
	return func() {
		cancel()
		<-done
	}, nil
}

// imageInputs returns the recipe of the default branch and the Xcode of the host.
func imageInputs(ctx context.Context, recipe github.RepositoryFile, builder *tart.Builder) (tart.ImageInputs, error) {
	ctx, cancel := context.WithTimeout(ctx, inputsTimeout)
	defer cancel()
	content, err := recipe.Read(ctx)
	if err != nil {
		return tart.ImageInputs{}, err
	}
	inputs, err := macimage.ParseRecipe(content)
	if err != nil {
		return tart.ImageInputs{}, err
	}
	inputs.XcodeVersion, inputs.XcodeBuild, err = builder.Xcode(ctx)
	return inputs, err
}
