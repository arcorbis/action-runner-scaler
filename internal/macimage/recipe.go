package macimage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

var (
	// baseImagePattern is `<registry>/<path>[:<tag>]@sha256:<64 lowercase hex>`.
	baseImagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(:[0-9]+)?(/[a-z0-9._-]+)+(:[A-Za-z0-9_][A-Za-z0-9_.-]*)?@sha256:[0-9a-f]{64}$`)
	versionPattern   = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	sha256Pattern    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ParseRecipe returns the inputs that a recipe names: every input but the Xcode of the host. The base image loses
// its tag, since tart finds no image by a tag and a digest together.
func ParseRecipe(content []byte) (tart.ImageInputs, error) {
	var recipe struct {
		BaseImage     string `json:"base_image"`
		RunnerVersion string `json:"runner_version"`
		RunnerSHA256  string `json:"runner_sha256"`
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&recipe); err != nil {
		return tart.ImageInputs{}, fmt.Errorf("read the image recipe: %w", err)
	}
	switch {
	case !baseImagePattern.MatchString(recipe.BaseImage):
		return tart.ImageInputs{}, errors.New("the base_image of the image recipe is not pinned by a digest")
	case !versionPattern.MatchString(recipe.RunnerVersion):
		return tart.ImageInputs{}, errors.New("the runner_version of the image recipe is not vX.Y.Z")
	case !sha256Pattern.MatchString(recipe.RunnerSHA256):
		return tart.ImageInputs{}, errors.New("the runner_sha256 of the image recipe is not 64 hexadecimal digits")
	}
	name, digest, _ := strings.Cut(recipe.BaseImage, "@")
	if colon := strings.LastIndex(name, ":"); colon > strings.LastIndex(name, "/") {
		name = name[:colon]
	}
	return tart.ImageInputs{BaseImage: name + "@" + digest, RunnerVersion: recipe.RunnerVersion, RunnerSHA256: recipe.RunnerSHA256}, nil
}
