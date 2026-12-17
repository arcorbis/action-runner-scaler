package credentials

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// redacted stands for a secret in every format of a Token or a Key.
	redacted = "[redacted]"
	// stderrBytes bounds the first line of standard error that an error carries.
	stderrBytes = 200
	// outputBytes bounds what FetchKey reads from each output stream of bws.
	outputBytes = 1 << 20
	waitDelay   = 5 * time.Second
	// MaxKeyBytes bounds a private key in PEM form, from a file or from bws.
	MaxKeyBytes = 16 << 10
)

var (
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	keyTypes    = []string{"PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY"}
)

// Key is a private key in PEM form that prints as a placeholder. Only Reveal returns it. A Key stays in memory.
type Key struct {
	// A pointer keeps the value out of a format of an enclosing struct.
	value *string
}

// Reveal returns the PEM text, or an empty string for the zero Key.
func (k Key) Reveal() string {
	if k.value == nil {
		return ""
	}
	return *k.value
}

// Format writes the placeholder for every verb.
func (k Key) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, redacted)
}

// MarshalJSON writes the placeholder as a JSON string.
func (k Key) MarshalJSON() ([]byte, error) {
	return json.Marshal(redacted)
}

// ValidateSecretID returns an error naming the id unless it is a UUID, the only form `bws secret get` receives.
func ValidateSecretID(secretID string) error {
	if !uuidPattern.MatchString(secretID) {
		return fmt.Errorf("secret id %q is not a UUID", secretID)
	}
	return nil
}

// FetchKey runs `bws secret get <secretID> --output json` with the binary at bwsPath, an absolute path.
// The child process receives BWS_ACCESS_TOKEN and HOME and nothing else.
// The `value` of the JSON output must be a PEM private key. An error names the secret id and the exit code.
// It never holds standard output; it holds the first line of standard error without the token.
func FetchKey(ctx context.Context, bwsPath string, token Token, secretID string) (Key, error) {
	if !filepath.IsAbs(bwsPath) {
		return Key{}, fmt.Errorf("bws path %q is not absolute", bwsPath)
	}
	if err := ValidateSecretID(secretID); err != nil {
		return Key{}, err
	}
	secret := token.Reveal()
	command := exec.CommandContext(ctx, bwsPath, "secret", "get", secretID, "--output", "json")
	command.Env = []string{"BWS_ACCESS_TOKEN=" + secret, "HOME=" + os.Getenv("HOME")}
	command.WaitDelay = waitDelay
	var stdout, stderr bytes.Buffer
	command.Stdout = &limitedWriter{buffer: &stdout, left: outputBytes}
	command.Stderr = &limitedWriter{buffer: &stderr, left: outputBytes}
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return Key{}, fmt.Errorf("bws secret get %s exited with code %d%s", secretID, exit.ExitCode(), firstLine(stderr.String(), secret))
		}
		return Key{}, fmt.Errorf("run bws for secret %s: %s", secretID, scrub(err.Error(), secret))
	}
	value, err := keyOf(stdout.Bytes())
	if err != nil {
		return Key{}, fmt.Errorf("bws secret get %s: %w", secretID, err)
	}
	return Key{value: &value}, nil
}

func keyOf(output []byte) (string, error) {
	var parsed struct {
		Value *string `json:"value"`
	}
	if err := json.Unmarshal(output, &parsed); err != nil {
		return "", errors.New("output is not JSON with a string value")
	}
	if parsed.Value == nil {
		return "", errors.New("output has no value")
	}
	if err := checkKey(*parsed.Value); err != nil {
		return "", fmt.Errorf("value %w", err)
	}
	return *parsed.Value, nil
}

// checkKey returns an error unless text is a PEM private key of at most MaxKeyBytes. The error never holds text.
func checkKey(text string) error {
	if len(text) > MaxKeyBytes {
		return fmt.Errorf("is larger than %d bytes", MaxKeyBytes)
	}
	block, _ := pem.Decode([]byte(text))
	if block == nil || !isKeyType(block.Type) {
		return errors.New("is not a PEM private key")
	}
	return nil
}

func isKeyType(name string) bool {
	for _, t := range keyTypes {
		if name == t {
			return true
		}
	}
	return false
}

// firstLine returns ": <line>" for the first line of text, scrubbed of the secret and cut at stderrBytes, or "" for no text.
func firstLine(text, secret string) string {
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(scrub(line, secret))
	if line == "" {
		return ""
	}
	return ": " + cut(line, stderrBytes)
}

func scrub(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, redacted)
}

// cut returns at most limit bytes of text, ending on a character boundary.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// limitedWriter keeps the first bytes it is given and drops the rest.
type limitedWriter struct {
	buffer *bytes.Buffer
	left   int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.left > 0 {
		keep := min(len(p), w.left)
		w.buffer.Write(p[:keep])
		w.left -= keep
	}
	return len(p), nil
}
