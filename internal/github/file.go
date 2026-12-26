package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/actions/scaleset"
)

const (
	// maxFileBytes bounds the file of a repository, and maxAnswerBytes an answer of the API.
	maxFileBytes   = 64 << 10
	maxAnswerBytes = 4 << 20
)

// RepositoryFile is a file on the default branch of a repository, read through the GitHub App.
type RepositoryFile struct {
	Client *http.Client
	// APIBase is the GitHub API root, without a final slash.
	APIBase string
	// Tokens signs the JWT of the App.
	Tokens         scaleset.JWTProvider
	InstallationID int64
	// Repository is `<owner>/<name>`.
	Repository string
	Path       string
}

// refused is an answer of GitHub other than the one the request asks for.
type refused struct {
	request string
	status  int
}

func (e refused) Error() string { return e.SafeMessage() }

// SafeMessage names the request and the status.
func (e refused) SafeMessage() string {
	return "GitHub refused the " + e.request + ": status " + strconv.Itoa(e.status)
}

// Read returns the content of the file on the default branch. It asks for an installation token that reads the content of that repository alone.
func (f RepositoryFile) Read(ctx context.Context) ([]byte, error) {
	jwt, err := f.Tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("sign the App token: %w", err)
	}
	_, name, _ := strings.Cut(f.Repository, "/")
	scope, err := json.Marshal(map[string]any{"repositories": []string{name}, "permissions": map[string]string{"contents": "read"}})
	if err != nil {
		return nil, err
	}
	var access struct {
		Token string `json:"token"`
	}
	answer, err := f.request(ctx, "installation token", http.MethodPost,
		"/app/installations/"+strconv.FormatInt(f.InstallationID, 10)+"/access_tokens", jwt, "application/vnd.github+json", scope, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(answer, &access); err != nil || access.Token == "" {
		return nil, errors.New("read the installation token")
	}
	content, err := f.request(ctx, "file of the repository", http.MethodGet, "/repos/"+f.Repository+"/contents/"+f.Path,
		access.Token, "application/vnd.github.raw+json", nil, http.StatusOK)
	if err != nil {
		return nil, err
	}
	if len(content) > maxFileBytes {
		return nil, errors.New("the file of the repository is too large")
	}
	return content, nil
}

func (f RepositoryFile) request(ctx context.Context, what, method, path, token, accept string, body []byte, want int) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, method, f.APIBase+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", accept)
	response, err := f.Client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("request the %s: %w", what, err)
	}
	defer response.Body.Close()
	if response.StatusCode != want {
		return nil, refused{request: what, status: response.StatusCode}
	}
	return io.ReadAll(io.LimitReader(response.Body, maxAnswerBytes))
}
