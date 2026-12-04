package secrets

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The child of Fetch receives BWS_ACCESS_TOKEN and HOME only. The fake is a symlink named fakeName to the test binary.
// It reads its script from fakeScript in the directory HOME names, and records its call in fakeRecord there.
const (
	fakeName   = "bws-fake"
	fakeScript = "fake-script.json"
	fakeRecord = "fake-record.json"
	// tokenMark in the script's Stderr stands for the value of BWS_ACCESS_TOKEN.
	tokenMark = "{token}"
)

type script struct {
	Stdout string
	Stderr string
	Exit   int
}

type call struct {
	Arguments   []string
	Environment []string
}

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == fakeName {
		os.Exit(fake())
	}
	os.Exit(m.Run())
}

func fake() int {
	home := os.Getenv("HOME")
	line, err := json.Marshal(call{Arguments: os.Args[1:], Environment: os.Environ()})
	if err != nil {
		return 90
	}
	if err := os.WriteFile(filepath.Join(home, fakeRecord), line, 0o600); err != nil {
		return 91
	}
	content, err := os.ReadFile(filepath.Join(home, fakeScript))
	if err != nil {
		return 92
	}
	var s script
	if err := json.Unmarshal(content, &s); err != nil {
		return 93
	}
	fmt.Fprint(os.Stdout, s.Stdout)
	fmt.Fprint(os.Stderr, strings.ReplaceAll(s.Stderr, tokenMark, os.Getenv("BWS_ACCESS_TOKEN")))
	return s.Exit
}

// install returns the path of a fake bws that follows s, and sets HOME to the directory that holds its script.
func install(t *testing.T, s script) string {
	t.Helper()
	home := t.TempDir()
	content, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, fakeScript), content, 0o600); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, fakeName)
	if err := os.Symlink(binary, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return path
}

func recorded(t *testing.T, bws string) call {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(filepath.Dir(bws), fakeRecord))
	if err != nil {
		t.Fatal(err)
	}
	var c call
	if err := json.Unmarshal(content, &c); err != nil {
		t.Fatal(err)
	}
	return c
}
