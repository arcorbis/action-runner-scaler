package podman

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

func TestResourceWindowWeightsIntervalsAndPreservesKernelPeak(t *testing.T) {
	start := time.Unix(0, 0)
	window := resourceWindow{}
	window.add(resourceSample{at: start, memory: 100, peak: 200, cpu: 100_000})
	window.add(resourceSample{at: start.Add(2 * time.Second), memory: 300, peak: 500, cpu: 2_100_000, oomKills: 1})
	window.add(resourceSample{at: start.Add(6 * time.Second), memory: 500, peak: 700, cpu: 10_100_000, oomKills: 1, throttled: 1_000_000})
	window.add(resourceSample{at: start.Add(7 * time.Second), memory: 5, peak: 1_000, cpu: 10})
	want := runner.ContainerResources{
		Samples: 3, Window: 6 * time.Second, MemoryMinBytes: 100, MemoryPeakBytes: 700,
		MemoryMeanBytes: 2000.0 / 6, OOMKills: 1, CPUSeconds: 10,
		CPUMinCores: 1, CPUMaxCores: 2, CPUMeanCores: 10.0 / 6, CPUThrottledSeconds: 1,
	}
	if window.usage != want {
		t.Errorf("usage = %+v, want %+v", window.usage, want)
	}
}

func TestResourceSampleRequiresAllExpectedCgroupValues(t *testing.T) {
	data := "100\n200\nusage_usec 1000000\nthrottled_usec 50\noom 2\noom_kill 1\n"
	at := time.Unix(0, 0)
	got, ok := parseResourceSample(at, data)
	want := resourceSample{at: at, memory: 100, peak: 200, cpu: 1_000_000, throttled: 50, oomKills: 1}
	if !ok || got != want {
		t.Fatalf("sample = %+v, %v, want %+v", got, ok, want)
	}
	for _, invalid := range []string{"", "100\n200", strings.Replace(data, "oom_kill 1", "oom_kill invalid", 1)} {
		if _, ok := parseResourceSample(at, invalid); ok {
			t.Errorf("accepted an incomplete sample %q", invalid)
		}
	}
}

func TestResourceLogUsesTheScalerEnvelopeAndOmitsUnknownValues(t *testing.T) {
	var output bytes.Buffer
	runtime := Runtime{Logger: slog.New(logging.NewHandler(&output, logging.Resource{}, slog.LevelInfo))}
	request := runner.Request{Name: "private-host-small-deadbeef", Class: runner.Class{Name: "small"}, JITConfig: "secret-personal-config"}
	runtime.reportResources(request, runner.ContainerResources{Samples: 1, MemoryPeakBytes: 100, OOMKills: 1})
	var record struct {
		Timestamp  time.Time      `json:"timestamp"`
		Severity   string         `json:"severity_text"`
		Number     int            `json:"severity_number"`
		Event      string         `json:"event_name"`
		Body       string         `json:"body"`
		Attributes map[string]any `json:"attributes"`
	}
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record.Timestamp.IsZero() || record.Severity != "INFO" || record.Number != 9 ||
		record.Event != "runner.container.resources" || record.Body != "runner container resources recorded" {
		t.Fatalf("unexpected log envelope: %+v", record)
	}
	if record.Attributes["runner.id"] != "deadbeef" || record.Attributes["runner.container.memory.peak"] != float64(100) ||
		record.Attributes["runner.container.memory.oom_kills"] != float64(1) || record.Attributes["container.cpu.usage"] != nil {
		t.Errorf("unexpected resource attributes: %+v", record.Attributes)
	}
	if strings.Contains(output.String(), "private-host") || strings.Contains(output.String(), request.JITConfig) {
		t.Error("resource event disclosed a host or JIT configuration")
	}
}
