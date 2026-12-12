package logging_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

func TestADurationIsWrittenInSeconds(t *testing.T) {
	attribute := logging.Seconds("runner.duration", 90*time.Second+250*time.Millisecond)
	if attribute.Key != "runner.duration" || attribute.Value.Kind() != slog.KindFloat64 || attribute.Value.Float64() != 90.25 {
		t.Fatalf("attribute = %v %s, want runner.duration 90.25 as a float", attribute, attribute.Value.Kind())
	}
}
