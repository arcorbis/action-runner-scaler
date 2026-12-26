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

func TestTheWorkingSetLeavesOutTheInactiveFileCache(t *testing.T) {
	data := "1000\n2000\nusage_usec 1\nthrottled_usec 0\noom_kill 0\nanon 300\nactive_file 100\ninactive_file 600\n"
	got, ok := parseResourceSample(time.Unix(0, 0), data)
	if !ok || !got.hasWorkingSet || got.workingSet != 400 {
		t.Fatalf("sample = %+v, %v, want a working set of 400", got, ok)
	}
	if got, _ := parseResourceSample(time.Unix(0, 0), strings.Replace(data, "inactive_file 600", "inactive_file 5000", 1)); got.workingSet != 0 {
		t.Errorf("working set = %d with more inactive file cache than memory, want 0", got.workingSet)
	}
	if got, ok := parseResourceSample(time.Unix(0, 0), strings.Replace(data, "inactive_file 600\n", "", 1)); !ok || got.hasWorkingSet {
		t.Errorf("sample = %+v, %v, want a sample without a working set", got, ok)
	}
}

func TestTheWorkingSetIsPeakedAndWeightedLikeMemory(t *testing.T) {
	start := time.Unix(0, 0)
	window := resourceWindow{}
	window.add(resourceSample{at: start, memory: 900, cpu: 0, workingSet: 100, hasWorkingSet: true})
	window.add(resourceSample{at: start.Add(2 * time.Second), memory: 900, cpu: 1, workingSet: 300, hasWorkingSet: true})
	window.add(resourceSample{at: start.Add(4 * time.Second), memory: 900, cpu: 2, workingSet: 100, hasWorkingSet: true})
	u := window.usage
	if !u.WorkingSetKnown || u.WorkingSetPeakBytes != 300 || u.WorkingSetMeanBytes != 200 {
		t.Fatalf("usage = %+v, want a working set peak of 300 and mean of 200", u)
	}
	window.add(resourceSample{at: start.Add(6 * time.Second), memory: 900, cpu: 3})
	if u := window.usage; u.WorkingSetKnown || u.WorkingSetPeakBytes != 0 || u.WorkingSetMeanBytes != 0 {
		t.Errorf("usage = %+v after a sample without a working set, want it unknown", u)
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
		record.Attributes["runner.container.memory.oom_kills"] != float64(1) || record.Attributes["container.cpu.usage"] != nil ||
		record.Attributes["runner.container.memory.working_set.peak"] != nil || record.Attributes["vcs.repository.name"] != nil {
		t.Errorf("unexpected resource attributes: %+v", record.Attributes)
	}
	if strings.Contains(output.String(), "private-host") || strings.Contains(output.String(), request.JITConfig) {
		t.Error("resource event disclosed a host or JIT configuration")
	}
}

func TestResourceLogNamesTheJobAndTheProcessorsOfTheRunner(t *testing.T) {
	var output bytes.Buffer
	runtime := Runtime{Logger: slog.New(logging.NewHandler(&output, logging.Resource{}, slog.LevelInfo))}
	runtime.reportResources(runner.Request{
		Name: "private-host-small-deadbeef", Class: runner.Class{Name: "small", CPUs: 2},
		Job: func() []slog.Attr { return []slog.Attr{slog.String("cicd.pipeline.task.name", "Tests")} },
	}, runner.ContainerResources{Samples: 1})
	var record struct {
		Attributes map[string]any `json:"attributes"`
	}
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record.Attributes["cicd.pipeline.task.name"] != "Tests" || record.Attributes["runner.container.cpu.limit"] != float64(2) {
		t.Errorf("attributes = %+v, want the job and 2 processors", record.Attributes)
	}
}

func TestResourceLogCarriesTheWorkingSetWhenKnown(t *testing.T) {
	var output bytes.Buffer
	runtime := Runtime{Logger: slog.New(logging.NewHandler(&output, logging.Resource{}, slog.LevelInfo))}
	request := runner.Request{Name: "private-host-small-deadbeef", Class: runner.Class{Name: "small"}}
	runtime.reportResources(request, runner.ContainerResources{
		Samples: 2, Window: time.Second, WorkingSetKnown: true, WorkingSetPeakBytes: 300, WorkingSetMeanBytes: 200,
	})
	var record struct {
		Attributes map[string]any `json:"attributes"`
	}
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record.Attributes["runner.container.memory.working_set.peak"] != float64(300) ||
		record.Attributes["runner.container.memory.working_set.mean"] != float64(200) {
		t.Errorf("unexpected working set attributes: %+v", record.Attributes)
	}
}
