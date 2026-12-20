package runner

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	suffixBytes = 4
	maxLength   = 64
)

var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// NewName returns `<host>-<class>-<random>`. A nil source reads from the system random generator.
func NewName(host string, class ClassName, source io.Reader) (string, error) {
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

// IsName reports whether name has the generated form for this host and class.
func IsName(host string, class ClassName, name string) bool {
	suffix, matched := strings.CutPrefix(name, host+"-"+string(class)+"-")
	if !matched || len(suffix) != hex.EncodedLen(suffixBytes) || suffix != strings.ToLower(suffix) {
		return false
	}
	_, err := hex.DecodeString(suffix)
	return err == nil
}

// ID returns the random suffix of a runner name, which names the runner in a log line without its host.
// A name without a dash is its own ID.
func ID(name string) string {
	return name[strings.LastIndex(name, "-")+1:]
}
