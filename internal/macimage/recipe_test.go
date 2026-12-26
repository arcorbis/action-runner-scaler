package macimage_test

import (
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/macimage"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

var (
	digest = "sha256:" + strings.Repeat("a", 64)
	sum    = strings.Repeat("b", 64)
)

func recipe(base, version, checksum, more string) []byte {
	return []byte(`{"base_image":"` + base + `","runner_version":"` + version + `","runner_sha256":"` + checksum + `"` + more + `}`)
}

func TestARecipeGivesTheBaseImageWithoutItsTag(t *testing.T) {
	for _, base := range []string{"registry.example.test/org/base@" + digest, "registry.example.test/org/base:latest@" + digest} {
		got, err := macimage.ParseRecipe(recipe(base, "v2.339.1", sum, ""))
		if err != nil {
			t.Fatalf("%s: %v", base, err)
		}
		want := tart.ImageInputs{BaseImage: "registry.example.test/org/base@" + digest, RunnerVersion: "v2.339.1", RunnerSHA256: sum}
		if got != want {
			t.Errorf("%s: inputs = %+v, want %+v", base, got, want)
		}
	}
}

func TestABadRecipeIsRefused(t *testing.T) {
	good := "registry.example.test/org/base@" + digest
	for name, content := range map[string][]byte{
		"a base image without a digest": recipe("registry.example.test/org/base:latest", "v2.339.1", sum, ""),
		"a version that is a command":   recipe(good, "v2;reboot", sum, ""),
		"a short checksum":              recipe(good, "v2.339.1", "abc", ""),
		"an unknown field":              recipe(good, "v2.339.1", sum, `,"other":1`),
		"not JSON":                      []byte("canary"),
	} {
		if _, err := macimage.ParseRecipe(content); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
