package credentials

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const groupAndOthers = fs.FileMode(0o077)

// ReadKeyFile reads the PEM private key of a regular file at an absolute path that gives nothing to group or others.
// An error names the file and never its content.
func ReadKeyFile(path string) (Key, error) {
	value, err := readKeyFile(path)
	if err != nil {
		return Key{}, fmt.Errorf("key file %s: %w", path, err)
	}
	return Key{value: &value}, nil
}

func readKeyFile(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("is not absolute")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("is not a regular file")
	}
	if info.Mode().Perm()&groupAndOthers != 0 {
		return "", fmt.Errorf("has mode %04o and must give nothing to group or others", info.Mode().Perm())
	}
	content, err := io.ReadAll(io.LimitReader(file, MaxKeyBytes+1))
	if err != nil {
		return "", err
	}
	if err := checkKey(string(content)); err != nil {
		return "", err
	}
	return string(content), nil
}
