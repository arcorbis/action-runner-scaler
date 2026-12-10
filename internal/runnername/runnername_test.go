package runnername

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

func TestNewJoinsHostClassAndSuffix(t *testing.T) {
	random := bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef})
	got, err := New("mac-mini", "medium", random)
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
		name, err := New("host", "small", nil)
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
	name, err := New("host", "large", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^host-large-[0-9a-f]{8}$`).MatchString(name) {
		t.Fatalf("name %q has the wrong shape", name)
	}
}

func TestNewNameIsAcceptedByTheContainerBuilder(t *testing.T) {
	name, err := New("host", "small", nil)
	if err != nil {
		t.Fatal(err)
	}
	class, err := sizeclass.Lookup("small")
	if err != nil {
		t.Fatal(err)
	}
	request := containerspec.Request{Class: class, Image: "image", RunnerName: name, JITConfig: "config", CPUs: []int{0}}
	if _, err := containerspec.Build(request); err != nil {
		t.Fatalf("Build refused %q: %v", name, err)
	}
}

func TestNewRefusesAHostThatCannotBePartOfAName(t *testing.T) {
	for _, host := range []string{"", "Host", "-host", "ho st", "ho_st", "hôte", "host-"} {
		if _, err := New(host, "small", nil); err == nil || !strings.Contains(err.Error(), "host") {
			t.Errorf("New(%q) error = %v, want one naming the host", host, err)
		}
	}
}

func TestNewRefusesAHostThatMakesTheNameTooLong(t *testing.T) {
	host := strings.Repeat("a", 64)
	if _, err := New(host, "small", nil); err == nil {
		t.Fatal("New accepted a name longer than 64 characters")
	}
	longest := strings.Repeat("a", 64-len("-small-")-8)
	name, err := New(longest, "small", nil)
	if err != nil {
		t.Fatalf("New refused a name of 64 characters: %v", err)
	}
	if len(name) != 64 {
		t.Fatalf("name length = %d, want 64", len(name))
	}
	oneTooLong := strings.Repeat("a", 64-len("-small-")-8+1)
	if _, err := New(oneTooLong, "small", nil); err == nil {
		t.Fatal("New accepted a name of 65 characters")
	}
}

func TestNewRefusesAnEmptyClass(t *testing.T) {
	if _, err := New("host", "", nil); err == nil || !strings.Contains(err.Error(), "class") {
		t.Fatalf("error = %v, want one naming the class", err)
	}
}

func TestNewReportsAFailingRandomSource(t *testing.T) {
	_, err := New("host", "small", io.LimitReader(bytes.NewReader([]byte{1, 2}), 2))
	if err == nil {
		t.Fatal("New accepted a short random source")
	}
	failing := errorReader{}
	if _, err := New("host", "small", failing); !errors.Is(err, errBroken) {
		t.Fatalf("error = %v, want the source error", err)
	}
}

var errBroken = errors.New("broken source")

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errBroken }
