package logging_test

import (
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

func TestAnEventAttributeNamesTheLine(t *testing.T) {
	logger, buffer := newLogger(t)
	logger.Info("runner started", logging.Event(logging.EventRunnerStarted))
	got := decode(t, buffer)
	if got["event_name"] != "runner.started" {
		t.Errorf("event_name = %v, want runner.started", got["event_name"])
	}
	if _, ok := got["attributes"]; ok {
		t.Errorf("the event is also an attribute: %v", got["attributes"])
	}
}
