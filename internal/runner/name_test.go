package runner_test

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/podman"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

func TestNewJoinsHostClassAndSuffix(t *testing.T) {
	random := bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef})
	got, err := runner.NewName("mac-mini", "medium", random)
	if err != nil {
		t.Fatal(err)
	}
	if want := "mac-mini-medium-deadbeef"; got != want {
		t.Fatalf("New = %q, want %q", got, want)
	}
}

func TestNewDrawsADifferentSuffixEachTime(t *testing.T) {
	seen := map[string]bool{}
	for range 500 {
		name, err := runner.NewName("host", "small", nil)
		if err != nil {
			t.Fatal(err)
		}
		if seen[name] {
			t.Fatalf("name %q drawn twice", name)
		}
		seen[name] = true
	}
}

func TestNewSuffixIsEightLowercaseHexDigits(t *testing.T) {
	name, err := runner.NewName("host", "large", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^host-large-[0-9a-f]{8}$`).MatchString(name) {
		t.Fatalf("name %q has the wrong shape", name)
	}
}

func TestNewNameIsAcceptedByTheContainerBuilder(t *testing.T) {
	name, err := runner.NewName("host", "small", nil)
	if err != nil {
		t.Fatal(err)
	}
	class, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	request := runner.Request{Name: name, Class: class, Image: "image", JITConfig: "config"}
	if _, err := podman.BuildInvocation(request); err != nil {
		t.Fatalf("Build refused %q: %v", name, err)
	}
}

func TestNewRefusesAHostThatCannotBePartOfAName(t *testing.T) {
	for _, host := range []string{"", "Host", "-host", "ho st", "ho_st", "hôte", "host-"} {
		if _, err := runner.NewName(host, "small", nil); err == nil || !strings.Contains(err.Error(), "host") {
			t.Errorf("NewName(%q) error = %v, want one naming the host", host, err)
		}
	}
}

func TestNewRefusesAHostThatMakesTheNameTooLong(t *testing.T) {
	host := strings.Repeat("a", 64)
	if _, err := runner.NewName(host, "small", nil); err == nil {
		t.Fatal("New accepted a name longer than 64 characters")
	}
	longest := strings.Repeat("a", 64-len("-small-")-8)
	name, err := runner.NewName(longest, "small", nil)
	if err != nil {
		t.Fatalf("New refused a name of 64 characters: %v", err)
	}
	if len(name) != 64 {
		t.Fatalf("name length = %d, want 64", len(name))
	}
	oneTooLong := strings.Repeat("a", 64-len("-small-")-8+1)
	if _, err := runner.NewName(oneTooLong, "small", nil); err == nil {
		t.Fatal("New accepted a name of 65 characters")
	}
}

func TestNewRefusesAnEmptyClass(t *testing.T) {
	if _, err := runner.NewName("host", "", nil); err == nil || !strings.Contains(err.Error(), "class") {
		t.Fatalf("error = %v, want one naming the class", err)
	}
}

func TestNewReportsAFailingRandomSource(t *testing.T) {
	_, err := runner.NewName("host", "small", io.LimitReader(bytes.NewReader([]byte{1, 2}), 2))
	if err == nil {
		t.Fatal("New accepted a short random source")
	}
	failing := errorReader{}
	if _, err := runner.NewName("host", "small", failing); !errors.Is(err, errBroken) {
		t.Fatalf("error = %v, want the source error", err)
	}
}

var errBroken = errors.New("broken source")

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errBroken }

func TestIDIsTheSuffixOfTheName(t *testing.T) {
	random := bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef})
	name, err := runner.NewName("canary-host", "medium", random)
	if err != nil {
		t.Fatal(err)
	}
	if got := runner.ID(name); got != "deadbeef" {
		t.Fatalf("ID(%q) = %q, want deadbeef", name, got)
	}
}

func TestIDOfANameWithoutADashIsTheName(t *testing.T) {
	if got := runner.ID("leftover"); got != "leftover" {
		t.Fatalf("ID = %q, want leftover", got)
	}
}
