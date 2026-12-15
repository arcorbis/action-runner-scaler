package github_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
)

func TestTheRecordOfEachPollIsWrittenAtDebug(t *testing.T) {
	logs := loggingtest.New()
	logger := github.QuietPolls(logs.Logger()).With(slog.String("runner.class", "small")).WithGroup("listener")
	for id := range 10 {
		logger.Info("Getting next message", slog.Int("lastMessageID", id))
	}
	logger.Info("Handling initial session statistics", slog.Int("totalAssignedJobs", 2))

	records := logs.Records()
	if len(records) != 11 {
		t.Fatalf("%d records, want 11", len(records))
	}
	for _, record := range records[:10] {
		if record.Level != slog.LevelDebug {
			t.Errorf("%q at %s, want DEBUG", record.Body, record.Level)
		}
	}
	if last := records[10]; last.Level != slog.LevelInfo || last.Attributes["listener.totalAssignedJobs"].Int64() != 2 {
		t.Errorf("%q at %s with %v, want INFO with its attributes", last.Body, last.Level, last.Attributes)
	}
	if records[0].Attributes["runner.class"].String() != "small" {
		t.Errorf("attributes = %v, want the class kept", records[0].Attributes)
	}
}

func TestNoPollLineReachesALogOfInfoAndAbove(t *testing.T) {
	var out bytes.Buffer
	logger := github.QuietPolls(slog.New(logging.NewHandler(&out, logging.Resource{}, nil)))
	for range 10 {
		logger.Info("Getting next message")
	}
	logger.Warn("Something else")

	if lines := strings.Count(out.String(), "\n"); lines != 1 || strings.Contains(out.String(), "Getting next message") {
		t.Errorf("log = %q, want only the other line", out.String())
	}
}
