package runnername

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

const (
	suffixBytes = 4
	maxLength   = 64
)

var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// New returns `<host>-<class>-<random>`. A nil source reads from the system random generator.
func New(host string, class sizeclass.Name, source io.Reader) (string, error) {
	if !hostPattern.MatchString(host) {
		return "", fmt.Errorf("host %q must hold lowercase letters, digits and inner dashes", host)
	}
	if class == "" {
		return "", errors.New("size class is missing")
	}
	if source == nil {
		source = rand.Reader
	}
	suffix := make([]byte, suffixBytes)
	if _, err := io.ReadFull(source, suffix); err != nil {
		return "", fmt.Errorf("draw the runner name suffix: %w", err)
	}
	name := fmt.Sprintf("%s-%s-%s", host, class, hex.EncodeToString(suffix))
	if len(name) > maxLength {
		return "", fmt.Errorf("runner name %q is longer than %d characters", name, maxLength)
	}
	return name, nil
}
