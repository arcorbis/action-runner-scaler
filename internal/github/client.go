package github

import (
	"context"
	"net/http"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
)

// Session is the message session of one scale set. *scaleset.MessageSessionClient satisfies it.
type Session interface {
	listener.Client
	Close(ctx context.Context) error
}

// Client manages scale sets, registers and removes runners, and opens message sessions.
type Client interface {
	ScaleSetClient
	// GenerateJitRunnerConfig issues the just-in-time configuration of one runner.
	GenerateJitRunnerConfig(ctx context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error)
	// GetRunnerByName finds a runner by its name.
	GetRunnerByName(ctx context.Context, name string) (*scaleset.RunnerReference, error)
	// RemoveRunner removes a runner by its ID.
	RemoveRunner(ctx context.Context, runnerID int64) error
	// MessageSessionClient opens the message session of a scale set for the owner.
	MessageSessionClient(ctx context.Context, scaleSetID int, owner string) (Session, error)
}

// Listener polls the messages of a scale set until its context ends. *listener.Listener satisfies it.
type Listener interface {
	Run(ctx context.Context, scaler listener.Scaler) error
}

// NewClient returns the client of a GitHub App installation, over the HTTP client of NewHTTPClient.
func NewClient(config scaleset.ClientWithGitHubAppConfig) (Client, error) {
	client, err := scaleset.NewClientWithGitHubApp(config, scaleset.WithHTTPClient(NewHTTPClient(scaleset.HTTPClientConfig{})))
	if err != nil {
		return nil, err
	}
	return sessionOpener{client}, nil
}

// NewClientWithJWTProvider returns the client of the scaleset library with the HTTP client of NewClient, signing its App JWTs through provider.
func NewClientWithJWTProvider(config scaleset.ClientWithJWTProviderConfig, provider scaleset.JWTProvider) (Client, error) {
	client, err := scaleset.NewClientWithJWTProvider(config, provider, scaleset.WithHTTPClient(NewHTTPClient(scaleset.HTTPClientConfig{})))
	if err != nil {
		return nil, err
	}
	return sessionOpener{client}, nil
}

// NewListener returns the listener of a message session.
func NewListener(session Session, config listener.Config) (Listener, error) {
	return listener.New(session, config)
}

// NewHTTPClient builds the scaleset HTTP client with Go's default TLS groups.
func NewHTTPClient(config scaleset.HTTPClientConfig) *http.Client {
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
