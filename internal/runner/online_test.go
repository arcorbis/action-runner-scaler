package runner_test

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

func TestOnlineOutputRecognizesTheCompleteListenerLineOnce(t *testing.T) {
	var output bytes.Buffer
	count := 0
	writer := runner.ObserveOnline(&output, func() { count++ })
	line := "2026-01-02 15:04:05Z: Listening for Jobs"
	chunks := []string{
		"Listening for Jobs\n", "not-a-real-timestamp: Listening for Jobs\n",
		strings.Repeat("x", 8192) + line + "\n",
		line + " soon\n", line[:15], line[15:] + "\r", "\n", line + "\n",
	}
	for i, chunk := range chunks {
		if n, err := io.WriteString(writer, chunk); n != len(chunk) || err != nil {
			t.Fatalf("write %d = %d, %v", i, n, err)
		}
		want := 0
		if i >= 6 {
			want = 1
		}
		if count != want {
			t.Fatalf("notifications after chunk %d = %d, want %d", i, count, want)
		}
	}
	if output.String() != strings.Join(chunks, "") {
		t.Error("diagnostic output changed")
	}
}
