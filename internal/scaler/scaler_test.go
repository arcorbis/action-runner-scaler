package scaler_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/runner/runnertest"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"github.com/arcorbis/action-runner-scaler/internal/scaler/scalertest"
)

const (
	testHost  = "mac-mini"
	testImage = "registry.invalid/runner:1"
	// testIdleDelay is the IdleDelay of every rig.
	testIdleDelay = time.Minute
)

type rig struct {
	scaler        *scaler.Scaler
	config        scaler.Config
	jobs          *scalertest.Jobs
	registrations *scalertest.Registrations
	runtime       *runnertest.Runtime
	places        scaler.Places
	logs          *loggingtest.Recorder
}

// newRig returns a scaler of the small class with the given number of places.
func newRig(t *testing.T, places int) *rig {
	t.Helper()
	return newRigWithRandom(t, places, nil)
}

func newRigWithRandom(t *testing.T, places int, random io.Reader) *rig {
	t.Helper()
	class, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := runner.NewPool(map[runner.ClassName]int{"small": places})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{
		jobs:          &scalertest.Jobs{},
		registrations: &scalertest.Registrations{JIT: sentinel},
		runtime:       &runnertest.Runtime{},
		places:        pool,
		logs:          loggingtest.New(),
	}
	t.Cleanup(r.runtime.ExitAll)
	r.config = scaler.Config{
		Host:          testHost,
		Class:         class,
		Image:         testImage,
		Jobs:          r.jobs,
		Registrations: r.registrations,
		Runtime:       r.runtime,
		Places:        pool,
		IdleDelay:     testIdleDelay,
		Random:        random,
		Logger:        r.logs.Logger(),
	}
	r.scaler, err = scaler.New(r.config)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) free(t *testing.T) int {
	t.Helper()
	free, err := r.places.Free("small")
	if err != nil {
		t.Fatal(err)
	}
	return free
}

// message returns a message that assigns the number of jobs and offers the request IDs.
func message(assigned int, requestIDs ...int64) scaler.Message {
	return scaler.Message{Assigned: &assigned, Available: requestIDs}
}

func TestNewRejectsAMissingOrInvalidField(t *testing.T) {
	class, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := runner.NewPool(map[runner.ClassName]int{"small": 1})
	if err != nil {
		t.Fatal(err)
	}
	valid := scaler.Config{
		Host:          testHost,
		Class:         class,
		Image:         testImage,
		Jobs:          &scalertest.Jobs{},
		Registrations: &scalertest.Registrations{JIT: sentinel},
		Runtime:       &runnertest.Runtime{},
		Places:        pool,
		IdleDelay:     time.Minute,
	}
	if _, err := scaler.New(valid); err != nil {
		t.Fatalf("New rejected a valid configuration: %v", err)
	}

	cases := []struct {
		field  string
		change func(*scaler.Config)
	}{
		{"Host", func(c *scaler.Config) { c.Host = "" }},
		{"Host", func(c *scaler.Config) { c.Host = "Mac_Mini" }},
		{"Class", func(c *scaler.Config) { c.Class = runner.Class{} }},
		{"Image", func(c *scaler.Config) { c.Image = "" }},
		{"Jobs", func(c *scaler.Config) { c.Jobs = nil }},
		{"Registrations", func(c *scaler.Config) { c.Registrations = nil }},
		{"Runtime", func(c *scaler.Config) { c.Runtime = nil }},
		{"Places", func(c *scaler.Config) { c.Places = nil }},
		{"IdleDelay", func(c *scaler.Config) { c.IdleDelay = 0 }},
		{"IdleDelay", func(c *scaler.Config) { c.IdleDelay = -time.Second }},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			config := valid
			c.change(&config)
			s, err := scaler.New(config)
			if err == nil {
				t.Fatalf("New accepted a configuration with a bad %s", c.field)
			}
			if s != nil {
				t.Fatal("New returned a scaler with an error")
			}
			if !strings.Contains(err.Error(), c.field) {
				t.Fatalf("New error = %q, want one naming %s", err, c.field)
			}
		})
	}
}

func TestOneAvailableJobStartsOneRunner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		if err := r.scaler.Scale(context.Background(), message(1, 4242)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		if calls := r.jobs.Calls(); len(calls) != 1 || !slices.Equal(calls[0], []int64{4242}) {
			t.Fatalf("AcquireJobs calls = %v, want one with 4242", calls)
		}
		runs := r.runtime.Requests()
		if len(runs) != 1 {
			t.Fatalf("%d runs, want 1", len(runs))
		}
		run := runs[0]
		name := run.Name
		if !regexp.MustCompile(`^mac-mini-small-[0-9a-f]{8}$`).MatchString(name) {
			t.Fatalf("name = %q, want mac-mini-small-<8 hex>", name)
		}
		if run.Class.Name != "small" || run.Image != testImage || run.JITConfig != sentinel {
			t.Fatalf("request = %v with class %s, want the small class, %s and the JIT configuration", run, run.Class.Name, testImage)
		}
		if got := r.registrations.Names(); !slices.Equal(got, []string{name}) {
			t.Fatalf("Registrations names = %q, want [%q]", got, name)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
	})
}

func TestTwoRunnersGetTwoNamesTheRegistrationsKnow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		if err := r.scaler.Scale(context.Background(), message(2, 1, 2)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		runs := r.runtime.Requests()
		if len(runs) != 2 {
			t.Fatalf("%d runs, want 2", len(runs))
		}
		first := runs[0].Name
		second := runs[1].Name
		if first == second {
			t.Fatalf("both runners are named %q", first)
		}
		if got := r.registrations.Names(); !slices.Equal(got, []string{first, second}) {
			t.Fatalf("Registrations names = %q, want [%q %q]", got, first, second)
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
		if calls := r.jobs.Calls(); len(calls) != 1 || !slices.Equal(calls[0], []int64{1, 2}) {
			t.Fatalf("AcquireJobs calls = %v, want one with [1 2]", calls)
		}
	})
}

func TestAFullClassPostponesARunnerUntilALaterMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		if err := r.scaler.Scale(context.Background(), message(3, 1, 2, 3)); err != nil {
			t.Fatalf("Scale with a full class: %v", err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 2 {
			t.Fatalf("%d runs, want 2", got)
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}

		if err := r.scaler.Scale(context.Background(), scaler.Message{}); err != nil {
			t.Fatalf("Scale(nil) with a full class: %v", err)
		}
		if got := len(r.runtime.Requests()); got != 2 {
			t.Fatalf("%d runs after a nil message with no free place, want 2", got)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.Scale(context.Background(), scaler.Message{}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 3 {
			t.Fatalf("%d runs after an exit and a nil message, want 3", got)
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
	})
}

func TestARedeliveredMessageStartsNoExtraRunner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 5)
		m := message(2, 10, 11)
		for range 3 {
			if err := r.scaler.Scale(context.Background(), m); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 2 {
			t.Fatalf("%d runs after a redelivered message, want 2", got)
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
		if got := len(r.jobs.Calls()); got < 1 {
			t.Fatal("AcquireJobs never called")
		}
	})
}

func TestAnAcquireJobsErrorIsReturnedAndStartsNothing(t *testing.T) {
	r := newRig(t, 2)
	r.jobs.Err = errors.New("service unavailable")
	err := r.scaler.Scale(context.Background(), message(1, 5))
	if err == nil || !errors.Is(err, r.jobs.Err) {
		t.Fatalf("Scale error = %v, want one wrapping the AcquireJobs error", err)
	}
	if got := len(r.runtime.Requests()); got != 0 {
		t.Fatalf("%d runs after an AcquireJobs error, want 0", got)
	}
	if got := len(r.registrations.Names()); got != 0 {
		t.Fatalf("%d configurations asked after an AcquireJobs error, want 0", got)
	}
	if got := r.free(t); got != 2 {
		t.Fatalf("Free = %d, want 2", got)
	}
}

func TestARegistrationsErrorIsReturnedAndReleasesThePlace(t *testing.T) {
	r := newRig(t, 2)
	r.registrations.Err = errors.New("configuration refused")
	err := r.scaler.Scale(context.Background(), message(1, 5))
	if err == nil || !errors.Is(err, r.registrations.Err) {
		t.Fatalf("Scale error = %v, want one wrapping the Registrations error", err)
	}
	names := r.registrations.Names()
	if len(names) != 1 || !strings.Contains(err.Error(), names[0]) {
		t.Fatalf("Scale error = %q, want one naming the runner %v", err, names)
	}
	if got := len(r.runtime.Requests()); got != 0 {
		t.Fatalf("%d runs after a Registrations error, want 0", got)
	}
	if got := r.free(t); got != 2 {
		t.Fatalf("Free = %d, want 2", got)
	}
	if got := r.scaler.Running(); got != 0 {
		t.Fatalf("Running = %d, want 0", got)
	}
}

func TestAnEmptyConfigurationReleasesThePlace(t *testing.T) {
	r := newRig(t, 1)
	r.registrations.JIT = ""
	if err := r.scaler.Scale(context.Background(), message(1, 5)); err == nil {
		t.Fatal("Scale accepted an empty configuration")
	}
	if got := len(r.runtime.Requests()); got != 0 {
		t.Fatalf("%d runs, want 0", got)
	}
	if got := r.free(t); got != 1 {
		t.Fatalf("Free = %d, want 1", got)
	}
}

func TestARuntimeErrorIsReturnedAndReleasesThePlace(t *testing.T) {
	r := newRig(t, 2)
	failure := errors.New("container refused")
	r.runtime.Fail = func(runner.Request) error { return failure }
	err := r.scaler.Scale(context.Background(), message(1, 5))
	if !errors.Is(err, failure) {
		t.Fatalf("Scale error = %v, want one wrapping the Runtime error", err)
	}
	names := r.registrations.Names()
	if len(names) != 1 || !strings.Contains(err.Error(), names[0]) {
		t.Fatalf("Scale error = %q, want one naming the runner %v", err, names)
	}
	if got := r.free(t); got != 2 {
		t.Fatalf("Free = %d, want 2", got)
	}
	if got := r.scaler.Running(); got != 0 {
		t.Fatalf("Running = %d, want 0", got)
	}
}

func TestARuntimeErrorLeavesTheRunnersAlreadyStarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		var calls atomic.Int32
		r.runtime.Fail = func(runner.Request) error {
			if calls.Add(1) == 2 {
				return errors.New("container refused")
			}
			return nil
		}
		if err := r.scaler.Scale(context.Background(), message(3, 1, 2, 3)); err == nil {
			t.Fatal("Scale hid the Runtime error")
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
		if got := r.free(t); got != 2 {
			t.Fatalf("Free = %d, want 2", got)
		}
	})
}

func TestAClassTheHostDoesNotServeIsAnError(t *testing.T) {
	class, err := runner.LookupClass("large")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := runner.NewPool(map[runner.ClassName]int{"small": 1})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &runnertest.Runtime{}
	s, err := scaler.New(scaler.Config{
		Host: testHost, Class: class, Image: testImage,
		Jobs: &scalertest.Jobs{}, Registrations: &scalertest.Registrations{JIT: sentinel}, Runtime: runtime, Places: pool, IdleDelay: testIdleDelay,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Scale(context.Background(), message(1, 5))
	if err == nil || !strings.Contains(err.Error(), "large") {
		t.Fatalf("Scale error = %v, want one naming the class", err)
	}
	if got := len(runtime.Requests()); got != 0 {
		t.Fatalf("%d runs, want 0", got)
	}
}

func TestAnExitReleasesThePlaceAndStopsCounting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		if err := r.scaler.Scale(context.Background(), message(2, 1, 2)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got, free := r.scaler.Running(), r.free(t); got != 2 || free != 0 {
			t.Fatalf("Running = %d and Free = %d, want 2 and 0", got, free)
		}

		r.runtime.Exit(1)
		synctest.Wait()
		if got, free := r.scaler.Running(), r.free(t); got != 1 || free != 1 {
			t.Fatalf("Running = %d and Free = %d after one exit, want 1 and 1", got, free)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if got, free := r.scaler.Running(), r.free(t); got != 0 || free != 2 {
			t.Fatalf("Running = %d and Free = %d after two exits, want 0 and 2", got, free)
		}
	})
}

func TestAMessageWithoutStatisticsKeepsTheDesiredCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		if err := r.scaler.Scale(context.Background(), message(1, 1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		for _, m := range []scaler.Message{
			{},
			{JobsStarted: []scaler.Job{{Runner: "mac-mini-small-00000000"}}},
		} {
			if err := r.scaler.Scale(context.Background(), m); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("%d runs, want 1", got)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.Scale(context.Background(), scaler.Message{}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 2 {
			t.Fatalf("%d runs after the exit, want 2: the desired count stays 1", got)
		}
	})
}

func TestNothingStartsBeforeAnyStatistics(t *testing.T) {
	r := newRig(t, 2)
	if err := r.scaler.Scale(context.Background(), scaler.Message{}); err != nil {
		t.Fatal(err)
	}
	if got := len(r.runtime.Requests()); got != 0 {
		t.Fatalf("%d runs, want 0", got)
	}
	if calls := r.jobs.Calls(); len(calls) != 0 {
		t.Fatalf("AcquireJobs called with %v for messages with no job", calls)
	}
}

func TestLoweringTheDesiredCountStopsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		if err := r.scaler.Scale(context.Background(), message(1, 1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if err := r.scaler.Scale(context.Background(), message(0)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d after the desired count fell to 0, want 1", got)
		}
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("%d runs, want 1", got)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if got := r.scaler.Running(); got != 0 {
			t.Fatalf("Running = %d after the exit, want 0", got)
		}
		if err := r.scaler.Scale(context.Background(), scaler.Message{}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("%d runs after the desired count was 0, want 1", got)
		}
	})
}

func TestTheJITConfigurationNeverReachesAnErrorOrALog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 4)
		// The failing runtime echoes its whole request, as a careless one could.
		var runs atomic.Int32
		r.runtime.Fail = func(request runner.Request) error {
			if runs.Add(1) > 1 {
				return fmt.Errorf("run failed: %v", request)
			}
			return nil
		}
		var returned []error
		returned = append(returned, r.scaler.Scale(context.Background(), message(2, 1, 2)))

		r.registrations.Err = errors.New("configuration refused")
		returned = append(returned, r.scaler.Scale(context.Background(), message(3, 3)))
		r.registrations.Err = nil

		r.runtime.Exit(0)
		synctest.Wait()

		for _, err := range returned {
			if err == nil {
				t.Fatal("a failing step returned no error")
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("the JIT configuration is in the error %q", err)
			}
		}
		logs := r.logs.String()
		if logs == "" {
			t.Fatal("nothing was logged")
		}
		if strings.Contains(logs, sentinel) || strings.Contains(logs, "ACTIONS_RUNNER_INPUT_JITCONFIG") {
			t.Fatalf("the log holds the JIT configuration or the environment:\n%s", logs)
		}
	})
}

func TestStartAndExitAreLoggedByIDAndClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		if err := r.scaler.Scale(context.Background(), message(1, 1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		name := r.runtime.Requests()[0].Name
		time.Sleep(90*time.Second + 500*time.Millisecond)
		r.runtime.Exit(0)
		synctest.Wait()

		r.logs.CheckAll(t, name, testHost)
		suffix := name[len(name)-8:]
		started := onlyEvent(t, r.logs, "runner.started")
		checkAttributes(t, started, map[string]any{"runner.id": suffix, "runner.class": "small"})
		exited := onlyEvent(t, r.logs, "runner.exited")
		checkAttributes(t, exited, map[string]any{"runner.id": suffix, "runner.class": "small", "runner.duration": 90.5, "runner.busy": false})
	})
}

func TestTheExitOfARunnerThatTookAJobIsLoggedBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		if err := r.scaler.Scale(context.Background(), message(1, 1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		name := r.runtime.Requests()[0].Name
		if err := r.scaler.Scale(context.Background(), scaler.Message{JobsStarted: []scaler.Job{{Runner: name}}}); err != nil {
			t.Fatal(err)
		}
		r.runtime.Exit(0)
		synctest.Wait()

		checkAttributes(t, onlyEvent(t, r.logs, "runner.exited"), map[string]any{"runner.busy": true})
	})
}

// onlyEvent returns the one record of the event, and fails when there is not exactly one.
func onlyEvent(t *testing.T, logs *loggingtest.Recorder, event string) loggingtest.Record {
	t.Helper()
	records := logs.Events(event)
	if len(records) != 1 {
		t.Fatalf("%d %s records, want 1:\n%s", len(records), event, logs)
	}
	return records[0]
}

// checkAttributes reports each attribute of want that the record lacks or holds with another value.
func checkAttributes(t *testing.T, record loggingtest.Record, want map[string]any) {
	t.Helper()
	for key, value := range want {
		got, ok := record.Attributes[key]
		if !ok || got.Any() != value {
			t.Errorf("%s: %s = %v, want %v", record.Event, key, got, value)
		}
	}
}

func TestRunningNeverExceedsTheDesiredCountOrThePlaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		steps := []struct {
			message scaler.Message
			exit    int
			want    int
		}{
			{message(1, 1), -1, 1},
			{message(5, 2, 3, 4, 5), -1, 3},
			{message(2), 0, 2},
			{scaler.Message{}, 1, 2},
			{message(0), -1, 2},
		}
		for i, step := range steps {
			if step.exit >= 0 {
				r.runtime.Exit(step.exit)
				synctest.Wait()
			}
			if err := r.scaler.Scale(context.Background(), step.message); err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			synctest.Wait()
			if got := r.scaler.Running(); got != step.want {
				t.Fatalf("step %d: Running = %d, want %d", i, got, step.want)
			}
		}
	})
}

func TestTheNameSuffixFromTheGivenSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRigWithRandom(t, 1, bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef}))
		if err := r.scaler.Scale(context.Background(), message(1, 1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		name := r.runtime.Requests()[0].Name
		if want := "mac-mini-small-deadbeef"; name != want {
			t.Fatalf("--name = %q, want %q", name, want)
		}
	})
}

const (
	leftoverA = "mac-mini-small-aaaaaaaa"
	leftoverB = "mac-mini-small-bbbbbbbb"
	leftoverC = "mac-mini-small-cccccccc"
)

func TestAdoptCountsTheLeftoverContainers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
		if got := r.runtime.Waited(); !slices.Equal(got, []string{leftoverA, leftoverB}) {
			t.Fatalf("Wait calls = %v, want both leftovers", got)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none", got)
		}
		if got := len(r.runtime.Requests()); got != 0 {
			t.Fatalf("%d runs, want none", got)
		}
	})
}

func TestTheExitOfAnAdoptedContainerReleasesItsPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		r.runtime.ExitName(leftoverA)
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d after one exit, want 1", got)
		}
		if got := r.free(t); got != 2 {
			t.Fatalf("Free = %d after one exit, want 2", got)
		}
		r.runtime.ExitName(leftoverB)
		synctest.Wait()
		if got := r.scaler.Running(); got != 0 {
			t.Fatalf("Running = %d after both exits, want 0", got)
		}
		if got := r.free(t); got != 3 {
			t.Fatalf("Free = %d after both exits, want 3", got)
		}
	})
}

func TestAnAdoptedRunnerTakesTheShareOfAStartedOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.runtime.Leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := r.scaler.Scale(context.Background(), message(3)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("%d runs, want 1: the adopted runner holds the other place", got)
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
	})
}

func TestAdoptedRunnersOverTheLimitKeepTheirPlacesUntilExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.registrations.Unregistered = true
		ctx := context.Background()
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		if err := r.scaler.Adopt(ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("stopped potentially busy runners: %v", got)
		}
		r.runtime.ExitName(leftoverA)
		synctest.Wait()
		if err := r.scaler.Scale(ctx, message(2)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Requests()); got != 0 {
			t.Fatalf("started %d runners while the class was full", got)
		}
		r.runtime.ExitName(leftoverB)
		synctest.Wait()
		if err := r.scaler.Scale(ctx, message(2)); err != nil {
			t.Fatal(err)
		}
		if got := len(r.runtime.Requests()); got != 1 {
			t.Fatalf("started %d runners after both adopted runners exited, want 1", got)
		}
	})
}

func TestAListErrorIsReturnedAndNothingIsCounted(t *testing.T) {
	r := newRig(t, 2)
	boom := errors.New("podman ps failed")
	r.runtime.ListErr = boom
	err := r.scaler.Adopt(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("Adopt error = %v, want one wrapping %v", err, boom)
	}
	if got := r.scaler.Running(); got != 0 {
		t.Fatalf("Running = %d, want 0", got)
	}
	if got := r.free(t); got != 2 {
		t.Fatalf("Free = %d, want 2", got)
	}
}

func TestAWaitErrorReleasesThePlaceAndIsReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		boom := errors.New("podman wait failed")
		r.runtime.WaitErr = map[string]error{leftoverA: boom}
		err := r.scaler.Adopt(context.Background())
		synctest.Wait()

		if !errors.Is(err, boom) {
			t.Fatalf("Adopt error = %v, want one wrapping %v", err, boom)
		}
		if !strings.Contains(err.Error(), leftoverA) {
			t.Fatalf("Adopt error = %q, want one naming %s", err, leftoverA)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1: only the other runner is adopted", got)
		}
		if got := r.free(t); got != 2 {
			t.Fatalf("Free = %d, want 2: the failed name holds no place", got)
		}
	})
}

func TestAWaitErrorOnTheOnlyNameCountsNothing(t *testing.T) {
	r := newRig(t, 1)
	r.runtime.Leftovers = []string{leftoverA}
	r.runtime.WaitErr = map[string]error{leftoverA: errors.New("gone")}
	if err := r.scaler.Adopt(context.Background()); err == nil {
		t.Fatal("Adopt returned no error")
	}
	if got := r.scaler.Running(); got != 0 {
		t.Fatalf("Running = %d, want 0", got)
	}
	if got := r.free(t); got != 1 {
		t.Fatalf("Free = %d, want 1", got)
	}
}

func TestAnUnknownClassIsAnAdoptError(t *testing.T) {
	r := newRig(t, 1)
	config := r.config
	config.Class.Name = "huge"
	rebuilt, err := scaler.New(config)
	if err != nil {
		t.Fatal(err)
	}
	r.scaler = rebuilt
	r.runtime.Leftovers = []string{leftoverA}
	if err := r.scaler.Adopt(context.Background()); err == nil {
		t.Fatal("Adopt returned no error")
	}
	if got := r.runtime.Stopped(); len(got) != 0 {
		t.Fatalf("Stop calls = %v: a class without places is no surplus", got)
	}
}

func TestASecondAdoptAdoptsNothingTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		for range 2 {
			if err := r.scaler.Adopt(context.Background()); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
		if got := r.runtime.Waited(); len(got) != 2 {
			t.Fatalf("Wait calls = %v, want 2", got)
		}
		if got := r.runtime.Stopped(); len(got) != 0 {
			t.Fatalf("Stop calls = %v, want none", got)
		}
	})
}

func TestAnAdoptedNameIsAdoptableAgainAfterItsExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.runtime.Leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		r.runtime.ExitName(leftoverA)
		synctest.Wait()
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
	})
}

func TestAStartedRunnerIsNotAdopted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		if err := r.scaler.Scale(context.Background(), message(1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		name := r.runtime.Requests()[0].Name
		r.runtime.Leftovers = []string{name}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
	})
}

func TestAdoptAndExitAreLoggedByIDAndClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.runtime.Leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		r.runtime.ExitName(leftoverA)
		synctest.Wait()

		r.logs.CheckAll(t, leftoverA, leftoverB, testHost)
		checkAttributes(t, onlyEvent(t, r.logs, "runner.adopted"), map[string]any{"runner.id": "aaaaaaaa", "runner.class": "small"})
		checkAttributes(t, onlyEvent(t, r.logs, "runner.exited"), map[string]any{"runner.id": "aaaaaaaa", "runner.busy": true})
	})
}

// armedClock reads the system clock until it is armed, then panics.
type armedClock struct{ armed atomic.Bool }

func (c *armedClock) Now() time.Time {
	if c.armed.Load() {
		panic("invented clock panic")
	}
	return time.Now()
}

func TestAPanicInTheExitWatcherWritesScalerPanickedAndExitsWithTwo(t *testing.T) {
	if loggingtest.IsChild(t) {
		r := newRig(t, 1)
		clock := &armedClock{}
		config := r.config
		config.Now = clock.Now
		config.Logger = loggingtest.StderrLogger(t)
		scale, err := scaler.New(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := scale.Scale(context.Background(), message(1)); err != nil {
			t.Fatal(err)
		}
		clock.armed.Store(true)
		// The runner exits before it takes a job: the exit watcher reads the clock.
		r.runtime.Exit(0)
		time.Sleep(10 * time.Second)
		return
	}
	exit := loggingtest.RunChild(t)
	if exit.Code != 2 {
		t.Fatalf("exit code %d, want 2: %s", exit.Code, exit.Stderr)
	}
	var panicked []string
	for line := range strings.Lines(exit.Stderr) {
		if strings.Contains(line, `"event_name":"scaler.panicked"`) {
			panicked = append(panicked, line)
		}
	}
	if len(panicked) != 1 || !strings.Contains(panicked[0], `scaler_test.(*armedClock).Now()`) || !strings.Contains(panicked[0], `(*Scaler).track.func1()`) {
		t.Fatalf("scaler.panicked lines = %q, want one naming the clock and the exit watcher", panicked)
	}
}

// exitedBeforeAJob starts one runner, ends it before any job and returns its name.
func (r *rig) exitedBeforeAJob(t *testing.T) string {
	t.Helper()
	r.startRunners(t, 1)
	name := r.runnerName(t, 0)
	r.runtime.Exit(0)
	synctest.Wait()
	return name
}

func TestARunnerThatExitsBeforeAJobIsRemovedFromGitHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		name := r.exitedBeforeAJob(t)
		if got := r.registrations.Removed(); !slices.Equal(got, []string{name}) {
			t.Fatalf("Remove calls = %q, want [%q]", got, name)
		}
		r.logs.CheckAll(t, name, testHost)
		checkAttributes(t, onlyEvent(t, r.logs, "runner.removed"), map[string]any{"runner.id": name[len(name)-8:], "runner.class": "small"})
	})
}

func TestAnIdleStoppedRunnerIsRemovedOnceItExits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.startRunners(t, 1)
		name := r.runnerName(t, 0)
		time.Sleep(testIdleDelay + time.Second)
		if err := r.scale(t, message(0)); err != nil {
			t.Fatal(err)
		}
		if got := r.registrations.Removed(); len(got) != 0 {
			t.Fatalf("Remove calls = %q before the exit, want none", got)
		}
		r.runtime.Exit(0)
		synctest.Wait()
		if got := r.registrations.Removed(); !slices.Equal(got, []string{name}) {
			t.Fatalf("Remove calls = %q, want [%q]", got, name)
		}
	})
}

func TestARunnerThatTookAJobIsNotRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.startRunners(t, 1)
		if err := r.scale(t, started(1, r.runnerName(t, 0))); err != nil {
			t.Fatal(err)
		}
		r.runtime.Exit(0)
		synctest.Wait()
		if got := r.registrations.Removed(); len(got) != 0 {
			t.Fatalf("Remove calls = %q, want none for a runner that took a job", got)
		}
	})
}

func TestAnAdoptedRunnerIsNotRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.runtime.Leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		r.runtime.ExitName(leftoverA)
		synctest.Wait()
		if got := r.registrations.Removed(); len(got) != 0 {
			t.Fatalf("Remove calls = %q, want none for an adopted runner", got)
		}
	})
}

func TestARunnerEndedByAShutdownIsNotRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		ctx, cancel := context.WithCancel(context.Background())
		if err := r.scaler.Scale(ctx, message(1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		cancel()
		r.runtime.Exit(0)
		synctest.Wait()
		if got := r.registrations.Removed(); len(got) != 0 {
			t.Fatalf("Remove calls = %q, want none after the shutdown", got)
		}
	})
}

func TestARunnerGitHubNoLongerHoldsIsNotLoggedAsRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.registrations.Unregistered = true
		r.exitedBeforeAJob(t)
		if got := len(r.logs.Events("runner.removed")) + len(r.logs.Events("runner.remove.failed")); got != 0 {
			t.Fatalf("%d removal records for a runner GitHub no longer holds, want none:\n%s", got, r.logs)
		}
	})
}

func TestARemovalFailureIsLoggedAndTheClassKeepsServing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.registrations.RemoveErr = errors.New("removal refused")
		name := r.exitedBeforeAJob(t)
		r.logs.CheckAll(t, name, testHost)
		failed := onlyEvent(t, r.logs, "runner.remove.failed")
		checkAttributes(t, failed, map[string]any{"runner.id": name[len(name)-8:], "runner.class": "small"})
		if got := r.logs.Events("runner.removed"); len(got) != 0 {
			t.Fatalf("a failed removal was logged as done:\n%s", r.logs)
		}
		if err := r.scale(t, message(1)); err != nil {
			t.Fatal(err)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d after a failed removal, want 1", got)
		}
	})
}

func TestAdoptStopsSurplusOnlyAfterGitHubRemovesItsRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		if err := r.scaler.Adopt(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !slices.Equal(r.registrations.Removed(), []string{leftoverB}) ||
			!slices.Equal(r.runtime.Stopped(), []string{leftoverB}) || r.scaler.Running() != 1 {
			t.Fatalf("remove %v, stop %v, running %d", r.registrations.Removed(), r.runtime.Stopped(), r.scaler.Running())
		}
	})
}

type busyRegistration struct {
	*scalertest.Registrations
	busy string
}

func (f busyRegistration) Remove(ctx context.Context, name string) (bool, error) {
	if name == f.busy {
		return false, nil
	}
	return f.Registrations.Remove(ctx, name)
}

func TestAdoptionCanRetireAnIdleRunnerBeforeAnOccupiedOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.config.Registrations = busyRegistration{r.registrations, leftoverB}
		scale, err := scaler.New(r.config)
		if err != nil {
			t.Fatal(err)
		}
		r.runtime.Leftovers = []string{leftoverA, leftoverB}
		if err := scale.Adopt(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{leftoverA}) {
			t.Errorf("stopped %v, want only the idle runner", got)
		}
		if got := r.runtime.Waited(); !slices.Equal(got, []string{leftoverB}) {
			t.Errorf("adopted %v, want only the busy runner", got)
		}
	})
}
