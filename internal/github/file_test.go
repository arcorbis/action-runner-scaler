package github_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

const (
	contentPath = "GET /repos/example-org/infra/contents/dir/recipe.json"
	tokenPath   = "POST /app/installations/42/access_tokens"
)

type jwtProvider struct{ err error }

func (p jwtProvider) Token(context.Context) (string, error) { return "canary-jwt", p.err }

// api answers each request by its method and URI, and records them with their authorization.
type api struct {
	status   map[string]int
	answers  map[string]string
	requests []string
	bodies   []string
}

func (a *api) RoundTrip(request *http.Request) (*http.Response, error) {
	key := request.Method + " " + request.URL.RequestURI()
	a.requests = append(a.requests, key+" "+request.Header.Get("Authorization"))
	if request.Body != nil {
		body, _ := io.ReadAll(request.Body)
		if len(body) > 0 {
			a.bodies = append(a.bodies, string(body))
		}
	}
	status, ok := a.status[key]
	if !ok {
		status = http.StatusOK
		if request.Method == http.MethodPost {
			status = http.StatusCreated
		}
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(a.answers[key])), Header: http.Header{}}, nil
}

func newRepositoryFile() (*api, github.RepositoryFile) {
	server := &api{status: map[string]int{}, answers: map[string]string{
		tokenPath:   `{"token":"canary-token"}`,
		contentPath: "canary-content",
	}}
	return server, github.RepositoryFile{
		Client: &http.Client{Transport: server}, APIBase: "https://api.example.test", Tokens: jwtProvider{},
		InstallationID: 42, Repository: "example-org/infra", Path: "dir/recipe.json",
	}
}

func TestAFileIsReadOnTheDefaultBranch(t *testing.T) {
	server, file := newRepositoryFile()
	content, err := file.Read(context.Background())
	if err != nil || string(content) != "canary-content" {
		t.Fatalf("Read = %q, %v", content, err)
	}
	want := []string{tokenPath + " Bearer canary-jwt", contentPath + " Bearer canary-token"}
	if !slices.Equal(server.requests, want) {
		t.Errorf("requests = %q, want %q", server.requests, want)
	}
	if want := []string{`{"permissions":{"contents":"read"},"repositories":["infra"]}`}; !slices.Equal(server.bodies, want) {
		t.Errorf("bodies = %q, want %q", server.bodies, want)
	}
}

func TestAReadThatGitHubRefusesNamesTheRequestAndTheStatus(t *testing.T) {
	for request, want := range map[string]string{
		tokenPath:   "GitHub refused the installation token: status 403",
		contentPath: "GitHub refused the file of the repository: status 403",
	} {
		server, file := newRepositoryFile()
		server.status[request] = http.StatusForbidden
		_, err := file.Read(context.Background())
		if got := logging.Message(err); got != want {
			t.Errorf("%s: message = %q, want %q", request, got, want)
		}
	}
}

func TestAReadWithoutAKeyAsksNothing(t *testing.T) {
	server, file := newRepositoryFile()
	file.Tokens = jwtProvider{err: errors.New("canary")}
	if _, err := file.Read(context.Background()); err == nil || len(server.requests) != 0 {
		t.Errorf("Read without a key: %v, %d requests", err, len(server.requests))
	}
}

func TestAFileAboveTheLimitIsRefused(t *testing.T) {
	server, file := newRepositoryFile()
	server.answers[contentPath] = strings.Repeat("x", 64<<10+1)
	if _, err := file.Read(context.Background()); err == nil {
		t.Error("a file above the limit was read")
	}
}
