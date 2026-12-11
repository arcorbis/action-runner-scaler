package credentialstest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The child of FetchKey receives BWS_ACCESS_TOKEN and HOME only. The fake is a symlink named Name to the test binary.
// It reads its script from ScriptFile in the directory HOME names, and records its call in RecordFile there.
const (
	Name       = "bws-fake"
	ScriptFile = "fake-script.json"
	RecordFile = "fake-record.json"
	// TokenMark in the Stderr of a script stands for the value of BWS_ACCESS_TOKEN.
	TokenMark = "{token}"
)

// Script is what the fake prints and the code it exits with.
type Script struct {
	Stdout string
	Stderr string
	Exit   int
}

// Call is what the fake received.
type Call struct {
	Arguments   []string
	Environment []string
}

// Main runs the fake when the test binary runs under Name, and the tests otherwise.
// A test package that uses Install calls it from its TestMain.
func Main(m *testing.M) {
	if filepath.Base(os.Args[0]) == Name {
		os.Exit(fake())
	}
	os.Exit(m.Run())
}

func fake() int {
	home := os.Getenv("HOME")
	line, err := json.Marshal(Call{Arguments: os.Args[1:], Environment: os.Environ()})
	if err != nil {
		return 90
	}
	if err := os.WriteFile(filepath.Join(home, RecordFile), line, 0o600); err != nil {
		return 91
	}
	content, err := os.ReadFile(filepath.Join(home, ScriptFile))
	if err != nil {
		return 92
	}
	var s Script
	if err := json.Unmarshal(content, &s); err != nil {
		return 93
	}
	fmt.Fprint(os.Stdout, s.Stdout)
	fmt.Fprint(os.Stderr, strings.ReplaceAll(s.Stderr, TokenMark, os.Getenv("BWS_ACCESS_TOKEN")))
	return s.Exit
}

// Install returns the path of a fake bws that follows s, and sets HOME to the directory that holds its script.
func Install(t *testing.T, s Script) string {
	t.Helper()
	home := t.TempDir()
	WriteScript(t, home, s)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, Name)
	if err := os.Symlink(binary, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return path
}

// WriteScript writes s as the script of a fake whose HOME is home.
func WriteScript(t *testing.T, home string, s Script) {
	t.Helper()
	content, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ScriptFile), content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Recorded returns the call that the fake at bws received.
func Recorded(t *testing.T, bws string) Call {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(filepath.Dir(bws), RecordFile))
	if err != nil {
		t.Fatal(err)
	}
	var c Call
	if err := json.Unmarshal(content, &c); err != nil {
		t.Fatal(err)
	}
	return c
}
