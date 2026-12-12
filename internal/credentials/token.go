package credentials

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	maximumBytes   = 4096
	groupAndOthers = fs.FileMode(0o077)
)

// Token is a secret that prints as a placeholder. Only Reveal returns it.
type Token struct {
	// A pointer keeps the value out of a format of an enclosing struct.
	value *string
}

// Reveal returns the secret, or an empty string for the zero Token.
func (t Token) Reveal() string {
	if t.value == nil {
		return ""
	}
	return *t.value
}

// Format writes the placeholder for every verb.
func (t Token) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, redacted)
}

// LoadToken reads the token of a regular file that only the current user can open, in a directory of the same kind.
// An error names the file and never its content.
func LoadToken(path string) (Token, error) {
	return LoadTokenOwnedBy(path, os.Getuid())
}

// LoadTokenOwnedBy reads the token as LoadToken does, from a file that the user of ID owner must own.
func LoadTokenOwnedBy(path string, owner int) (Token, error) {
	content, err := readPrivate(path, owner)
	if err != nil {
		return Token{}, fmt.Errorf("bootstrap file %s: %w", path, err)
	}
	value, err := oneToken(content)
	if err != nil {
		return Token{}, fmt.Errorf("bootstrap file %s: %w", path, err)
	}
	return Token{value: &value}, nil
}

func readPrivate(path string, user int) (string, error) {
	directory, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	if err := private(directory, user); err != nil {
		return "", fmt.Errorf("its directory %w", err)
	}
	listed, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !listed.Mode().IsRegular() {
		return "", errors.New("is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(listed, opened) {
		return "", errors.New("changed while it was opened")
	}
	if err := private(opened, user); err != nil {
		return "", fmt.Errorf("the file %w", err)
	}
	content, err := io.ReadAll(io.LimitReader(file, maximumBytes+1))
	if err != nil {
		return "", err
	}
	if len(content) > maximumBytes {
		return "", fmt.Errorf("is larger than %d bytes", maximumBytes)
	}
	return string(content), nil
}

func private(info fs.FileInfo, user int) error {
	status, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(status.Uid) != user {
		return errors.New("is not owned by the current user")
	}
	if info.Mode().Perm()&groupAndOthers != 0 {
		return fmt.Errorf("has mode %04o and must give nothing to group or others", info.Mode().Perm())
	}
	return nil
}

func oneToken(content string) (string, error) {
	if strings.TrimSpace(content) == "" {
		return "", errors.New("is empty")
	}
	value := strings.TrimSuffix(content, "\n")
	if strings.ContainsAny(value, " \t\r\n") {
		return "", errors.New("must hold the token alone on one line")
	}
	return value, nil
}
