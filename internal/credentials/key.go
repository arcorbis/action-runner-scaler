package credentials

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
)

const (
	// redacted stands for a secret in every format of a Key.
	redacted = "[redacted]"
	// MaxKeyBytes bounds a private key in PEM form.
	MaxKeyBytes = 16 << 10
)

var keyTypes = []string{"PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY"}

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
