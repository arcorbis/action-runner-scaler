package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/arcorbis/action-runner-scaler/internal/service/launchd"
	"github.com/arcorbis/action-runner-scaler/internal/service/systemd"
)

const (
	repository = "arcorbis/action-runner-scaler"
	sumsAsset  = "SHA256SUMS"
)

// DefaultMaxBinaryBytes and DefaultMaxSumsBytes cap the downloads when UpdateConfig leaves its limits at zero.
const (
	DefaultMaxBinaryBytes = 200 << 20
	DefaultMaxSumsBytes   = 64 << 10
)

var versionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

// Provenance checks that a binary digest comes from the release workflow.
type Provenance interface {
	// Verify returns nil when the lowercase hex sha256 digest has a verified attestation.
	Verify(ctx context.Context, digest string) error
}

// UpdateConfig describes one update.
type UpdateConfig struct {
	// Client performs every request.
	Client *http.Client
	// APIBase is the GitHub API root, without a final slash.
	APIBase string
	// Version is the running version. A value that is not a release tag always updates.
	Version string
	// Requested is the release tag to service. Empty selects the latest release.
	Requested string
	// GOOS and GOARCH select the release asset.
	GOOS, GOARCH string
	// TargetPath is the binary to replace. Its directory receives the temporary file.
	TargetPath string
	// Provenance verifies the downloaded binary.
	Provenance Provenance
	// MaxBinaryBytes and MaxSumsBytes cap the downloads. Zero selects DefaultMaxBinaryBytes and DefaultMaxSumsBytes.
	MaxBinaryBytes, MaxSumsBytes int64
}

// UpdateResult reports the release that the update reached.
type UpdateResult struct {
	// Tag is the target release tag.
	Tag string
	// Updated is false when the binary already was at Tag.
	Updated bool
}

type release struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (r release) url(name string) (string, bool) {
	for _, asset := range r.Assets {
		if asset.Name == name {
			return asset.URL, true
		}
	}
	return "", false
}

// AssetName returns the release asset of a platform.
func AssetName(goos, goarch string) string {
	return "action-runner-scaler_" + goos + "_" + goarch
}

// RestartCommands returns the commands that restart the service of the platform, in the order to run them.
// Each command is its name followed by its arguments.
func RestartCommands(goos string, uid int, home string) ([][]string, error) {
	switch goos {
	case "darwin":
		return launchd.RestartCommands(uid, home), nil
	case "linux":
		return systemd.RestartCommands(), nil
	default:
		return nil, fmt.Errorf("unsupported operating system %q", goos)
	}
}

// RestartChecks returns the read-only commands that succeed only when the current user can manage the service, in the order to run them.
func RestartChecks(goos string, uid int, home string) ([][]string, error) {
	switch goos {
	case "darwin":
		return launchd.CheckCommands(uid)
	case "linux":
		return systemd.CheckCommands(), nil
	default:
		return nil, fmt.Errorf("unsupported operating system %q", goos)
	}
}

// CheckServiceFile checks that the plist or the unit file of the service is a regular file that this process can read.
func CheckServiceFile(goos, home string) error {
	path, err := ServiceFilePath(goos, home)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("service file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("service file %s is not a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("service file: %w", err)
	}
	return file.Close()
}

// ValidVersion checks that a requested release tag is empty, which selects the latest release, or of the form vX.Y.Z.
func ValidVersion(version string) error {
	if version != "" && !versionPattern.MatchString(version) {
		return fmt.Errorf("version %q is not of the form vX.Y.Z", version)
	}
	return nil
}

// Update installs the requested release over the target binary after it checked the checksum and the provenance.
// Any failure leaves the target unchanged and removes the temporary file.
func Update(ctx context.Context, cfg UpdateConfig) (UpdateResult, error) {
	if err := ValidVersion(cfg.Requested); err != nil {
		return UpdateResult{}, err
	}
	maxBinary, maxSums := cfg.MaxBinaryBytes, cfg.MaxSumsBytes
	if maxBinary == 0 {
		maxBinary = DefaultMaxBinaryBytes
	}
	if maxSums == 0 {
		maxSums = DefaultMaxSumsBytes
	}
	c := fetcher{client: cfg.Client, agent: "action-runner-scaler/" + cfg.Version}

	rel, err := c.release(ctx, cfg.APIBase, cfg.Requested)
	if err != nil {
		return UpdateResult{}, err
	}
	if rel.Tag == cfg.Version {
		return UpdateResult{Tag: rel.Tag}, nil
	}
	name := AssetName(cfg.GOOS, cfg.GOARCH)
	binaryURL, ok := rel.url(name)
	if !ok {
		return UpdateResult{}, fmt.Errorf("release %s has no asset %s", rel.Tag, name)
	}
	sumsURL, ok := rel.url(sumsAsset)
	if !ok {
		return UpdateResult{}, fmt.Errorf("release %s has no asset %s", rel.Tag, sumsAsset)
	}
	sums, err := c.read(ctx, sumsURL, maxSums)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("download %s: %w", sumsAsset, err)
	}
	want, err := checksumOf(string(sums), name)
	if err != nil {
		return UpdateResult{}, err
	}

	temp, err := os.CreateTemp(filepath.Dir(cfg.TargetPath), ".action-runner-scaler-update-*")
	if err != nil {
		return UpdateResult{}, fmt.Errorf("create a temporary file: %w", err)
	}
	defer os.Remove(temp.Name())
	got, err := c.copy(ctx, binaryURL, temp, maxBinary)
	if err != nil {
		temp.Close()
		return UpdateResult{}, fmt.Errorf("download %s: %w", name, err)
	}
	if got != want {
		temp.Close()
		return UpdateResult{}, fmt.Errorf("checksum of %s is %s, %s lists %s", name, got, sumsAsset, want)
	}
	if err := cfg.Provenance.Verify(ctx, got); err != nil {
		temp.Close()
		return UpdateResult{}, fmt.Errorf("verify the provenance of %s: %w", name, err)
	}
	if err := commit(temp, cfg.TargetPath); err != nil {
		return UpdateResult{}, err
	}
	return UpdateResult{Tag: rel.Tag, Updated: true}, nil
}

// commit makes the temporary file executable, flushes it and renames it over the target.
func commit(temp *os.File, target string) error {
	if err := temp.Chmod(0o755); err != nil {
		temp.Close()
		return fmt.Errorf("set the mode of the new binary: %w", err)
	}
	syncErr := temp.Sync()
	closeErr := temp.Close()
	if err := errors.Join(syncErr, closeErr); err != nil {
		return fmt.Errorf("write the new binary: %w", err)
	}
	if err := os.Rename(temp.Name(), target); err != nil {
		return fmt.Errorf("replace the binary: %w", err)
	}
	return nil
}

// checksumOf returns the digest listed for name in sha256sum output.
func checksumOf(sums, name string) (string, error) {
	for line := range strings.SplitSeq(sums, "\n") {
		digest, file, ok := strings.Cut(strings.TrimSpace(line), "  ")
		if !ok || strings.TrimPrefix(file, "*") != name {
			continue
		}
		if raw, err := hex.DecodeString(digest); err != nil || len(raw) != sha256.Size || digest != strings.ToLower(digest) {
			return "", fmt.Errorf("checksum of %s in %s is malformed", name, sumsAsset)
		}
		return digest, nil
	}
	return "", fmt.Errorf("no checksum for %s in %s", name, sumsAsset)
}

type fetcher struct {
	client *http.Client
	agent  string
}

func (f fetcher) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", f.agent)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	return resp, nil
}

func (f fetcher) release(ctx context.Context, api, tag string) (release, error) {
	url := api + "/repos/" + repository + "/releases/latest"
	if tag != "" {
		url = api + "/repos/" + repository + "/releases/tags/" + tag
	}
	resp, err := f.get(ctx, url)
	if err != nil {
		return release{}, fmt.Errorf("look up the release: %w", err)
	}
	defer resp.Body.Close()
	var rel release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return release{}, fmt.Errorf("decode the release: %w", err)
	}
	if !versionPattern.MatchString(rel.Tag) {
		return release{}, fmt.Errorf("release tag %q is not of the form vX.Y.Z", rel.Tag)
	}
	return rel, nil
}

// read returns the body of url, which must not exceed limit bytes.
func (f fetcher) read(ctx context.Context, url string, limit int64) ([]byte, error) {
	resp, err := f.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("body exceeds %d bytes", limit)
	}
	return data, nil
}

// copy writes the body of url, which must not exceed limit bytes, to w and returns its hex sha256 digest.
func (f fetcher) copy(ctx context.Context, url string, w io.Writer, limit int64) (string, error) {
	resp, err := f.get(ctx, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, hash), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", fmt.Errorf("body exceeds %d bytes", limit)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
