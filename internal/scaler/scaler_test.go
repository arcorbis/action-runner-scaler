package scaler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"

	"github.com/arcorbis/action-runner-scaler/internal/capacity"
	"github.com/arcorbis/action-runner-scaler/internal/containerspec"
	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

const (
	testHost  = "mac-mini"
	testImage = "registry.invalid/runner:1"
	// testIdleDelay is the IdleDelay of every rig.
	testIdleDelay = time.Minute
)

type rig struct {
	scaler  *Scaler
	jobs    *fakeJobs
	configs *fakeConfigs
	runtime *fakeRuntime
	places  *capacity.Pool
	logs    *syncBuffer
}

// newRig returns a scaler of the small class with the given number of places.
func newRig(t *testing.T, places int) *rig {
	t.Helper()
	return newRigWithRandom(t, places, nil)
}

func newRigWithRandom(t *testing.T, places int, random io.Reader) *rig {
	t.Helper()
	return newRigWith(t, places, testHostCPUs, random)
}

func newRigWith(t *testing.T, places, hostCPUs int, random io.Reader) *rig {
	t.Helper()
	class, err := sizeclass.Lookup("small")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := capacity.New(map[sizeclass.Name]int{"small": places}, hostCPUs)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{
		jobs:    &fakeJobs{},
		configs: &fakeConfigs{},
		runtime: &fakeRuntime{},
		places:  pool,
		logs:    &syncBuffer{},
	}
	t.Cleanup(r.runtime.ExitAll)
	r.scaler, err = New(Config{
		Host:       testHost,
		Class:      class,
		Image:      testImage,
		ScaleSetID: 7,
		Jobs:       r.jobs,
		Configs:    r.configs,
		Runtime:    r.runtime,
		Places:     pool,
		IdleDelay:  testIdleDelay,
		Random:     random,
		Logger:     slog.New(slog.NewTextHandler(r.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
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

func message(assigned int, requestIDs ...int64) *scaleset.RunnerScaleSetMessage {
	m := &scaleset.RunnerScaleSetMessage{
		Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: assigned},
	}
	for _, id := range requestIDs {
		m.JobAvailableMessages = append(m.JobAvailableMessages, &scaleset.JobAvailable{
			JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: id},
		})
	}
	return m
}

func argumentAfter(t *testing.T, arguments []string, flag string) string {
	t.Helper()
	i := slices.Index(arguments, flag)
	if i < 0 || i+1 >= len(arguments) {
		t.Fatalf("arguments %q hold no value after %s", arguments, flag)
	}
	return arguments[i+1]
}

func TestNewRejectsAMissingOrInvalidField(t *testing.T) {
	class, err := sizeclass.Lookup("small")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := capacity.New(map[sizeclass.Name]int{"small": 1}, testHostCPUs)
	if err != nil {
		t.Fatal(err)
	}
	valid := Config{
		Host:       testHost,
		Class:      class,
		Image:      testImage,
		ScaleSetID: 1,
		Jobs:       &fakeJobs{},
		Configs:    &fakeConfigs{},
		Runtime:    &fakeRuntime{},
		Places:     pool,
		IdleDelay:  time.Minute,
	}
	if _, err := New(valid); err != nil {
		t.Fatalf("New rejected a valid configuration: %v", err)
	}

	cases := []struct {
		field  string
		change func(*Config)
	}{
		{"Host", func(c *Config) { c.Host = "" }},
		{"Host", func(c *Config) { c.Host = "Mac_Mini" }},
		{"Class", func(c *Config) { c.Class = sizeclass.Class{} }},
		{"Image", func(c *Config) { c.Image = "" }},
		{"ScaleSetID", func(c *Config) { c.ScaleSetID = 0 }},
		{"ScaleSetID", func(c *Config) { c.ScaleSetID = -3 }},
		{"Jobs", func(c *Config) { c.Jobs = nil }},
		{"Configs", func(c *Config) { c.Configs = nil }},
		{"Runtime", func(c *Config) { c.Runtime = nil }},
		{"Places", func(c *Config) { c.Places = nil }},
		{"IdleDelay", func(c *Config) { c.IdleDelay = 0 }},
		{"IdleDelay", func(c *Config) { c.IdleDelay = -time.Second }},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			config := valid
			c.change(&config)
			s, err := New(config)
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

func TestScalerImplementsTheListenerInterface(t *testing.T) {
	var _ listener.Scaler = (*Scaler)(nil)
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
		runs := r.runtime.Invocations()
		if len(runs) != 1 {
			t.Fatalf("%d runs, want 1", len(runs))
		}
		run := runs[0]
		name := argumentAfter(t, run.Arguments, "--name")
		if !regexp.MustCompile(`^mac-mini-small-[0-9a-f]{8}$`).MatchString(name) {
			t.Fatalf("--name = %q, want mac-mini-small-<8 hex>", name)
		}
		if got := argumentAfter(t, run.Arguments, "--label"); got != "action-runner-scaler.class=small" {
			t.Fatalf("--label = %q", got)
		}
		want := []string{testImage, "/home/runner/bin/Runner.Listener", "run"}
		if len(run.Arguments) < len(want) || !slices.Equal(run.Arguments[len(run.Arguments)-len(want):], want) {
			t.Fatalf("arguments must end with the image followed by %s %s", want[1], want[2])
		}
		for _, argument := range run.Arguments {
			if strings.Contains(argument, sentinel) {
				t.Fatalf("the JIT configuration is in the argument %q", argument)
			}
		}
		if want := "ACTIONS_RUNNER_INPUT_JITCONFIG=" + sentinel; !slices.Contains(run.Environment, want) {
			t.Fatalf("Environment = %q, want it to hold the JIT configuration", run.Environment)
		}
		if got := r.configs.Names(); !slices.Equal(got, []string{name}) {
			t.Fatalf("Configs names = %q, want [%q]", got, name)
		}
		if got := r.configs.scaleSetID; !slices.Equal(got, []int{7}) {
			t.Fatalf("Configs scale set IDs = %v, want [7]", got)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
		if got := r.free(t); got != 1 {
			t.Fatalf("Free = %d, want 1", got)
		}
	})
}

func TestTwoRunnersGetTwoNamesTheConfigsKnow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		if err := r.scaler.Scale(context.Background(), message(2, 1, 2)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		runs := r.runtime.Invocations()
		if len(runs) != 2 {
			t.Fatalf("%d runs, want 2", len(runs))
		}
		first := argumentAfter(t, runs[0].Arguments, "--name")
		second := argumentAfter(t, runs[1].Arguments, "--name")
		if first == second {
			t.Fatalf("both runners are named %q", first)
		}
		if got := r.configs.Names(); !slices.Equal(got, []string{first, second}) {
			t.Fatalf("Configs names = %q, want [%q %q]", got, first, second)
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
		if got := len(r.runtime.Invocations()); got != 2 {
			t.Fatalf("%d runs, want 2", got)
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}

		if err := r.scaler.Scale(context.Background(), nil); err != nil {
			t.Fatalf("Scale(nil) with a full class: %v", err)
		}
		if got := len(r.runtime.Invocations()); got != 2 {
			t.Fatalf("%d runs after a nil message with no free place, want 2", got)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.Scale(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Invocations()); got != 3 {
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
		if got := len(r.runtime.Invocations()); got != 2 {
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
	r.jobs.err = errors.New("service unavailable")
	err := r.scaler.Scale(context.Background(), message(1, 5))
	if err == nil || !errors.Is(err, r.jobs.err) {
		t.Fatalf("Scale error = %v, want one wrapping the AcquireJobs error", err)
	}
	if got := len(r.runtime.Invocations()); got != 0 {
		t.Fatalf("%d runs after an AcquireJobs error, want 0", got)
	}
	if got := len(r.configs.Names()); got != 0 {
		t.Fatalf("%d configurations asked after an AcquireJobs error, want 0", got)
	}
	if got := r.free(t); got != 2 {
		t.Fatalf("Free = %d, want 2", got)
	}
}

func TestAConfigsErrorIsReturnedAndReleasesThePlace(t *testing.T) {
	r := newRig(t, 2)
	r.configs.err = errors.New("configuration refused")
	err := r.scaler.Scale(context.Background(), message(1, 5))
	if err == nil || !errors.Is(err, r.configs.err) {
		t.Fatalf("Scale error = %v, want one wrapping the Configs error", err)
	}
	names := r.configs.Names()
	if len(names) != 1 || !strings.Contains(err.Error(), names[0]) {
		t.Fatalf("Scale error = %q, want one naming the runner %v", err, names)
	}
	if got := len(r.runtime.Invocations()); got != 0 {
		t.Fatalf("%d runs after a Configs error, want 0", got)
	}
	if got := r.free(t); got != 2 {
		t.Fatalf("Free = %d, want 2", got)
	}
	if got := r.scaler.Running(); got != 0 {
		t.Fatalf("Running = %d, want 0", got)
	}
}

func TestAnUnusableConfigurationReleasesThePlace(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeConfigs)
	}{
		{"nil configuration", func(f *fakeConfigs) { f.nilConfig = true }},
		{"empty configuration", func(f *fakeConfigs) {
			f.config = &scaleset.RunnerScaleSetJitRunnerConfig{}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, 1)
			c.setup(r.configs)
			if err := r.scaler.Scale(context.Background(), message(1, 5)); err == nil {
				t.Fatal("Scale accepted an unusable configuration")
			}
			if got := len(r.runtime.Invocations()); got != 0 {
				t.Fatalf("%d runs, want 0", got)
			}
			if got := r.free(t); got != 1 {
				t.Fatalf("Free = %d, want 1", got)
			}
		})
	}
}

func TestARuntimeErrorIsReturnedAndReleasesThePlace(t *testing.T) {
	r := newRig(t, 2)
	failure := errors.New("container refused")
	r.runtime.fail = func(containerspec.Invocation) error { return failure }
	err := r.scaler.Scale(context.Background(), message(1, 5))
	if !errors.Is(err, failure) {
		t.Fatalf("Scale error = %v, want one wrapping the Runtime error", err)
	}
	names := r.configs.Names()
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
		r.runtime.fail = func(containerspec.Invocation) error {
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
	class, err := sizeclass.Lookup("large")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := capacity.New(map[sizeclass.Name]int{"small": 1}, testHostCPUs)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &fakeRuntime{}
	s, err := New(Config{
		Host: testHost, Class: class, Image: testImage, ScaleSetID: 1,
		Jobs: &fakeJobs{}, Configs: &fakeConfigs{}, Runtime: runtime, Places: pool, IdleDelay: testIdleDelay,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Scale(context.Background(), message(1, 5))
	if err == nil || !strings.Contains(err.Error(), "large") {
		t.Fatalf("Scale error = %v, want one naming the class", err)
	}
	if got := len(runtime.Invocations()); got != 0 {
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

		for _, m := range []*scaleset.RunnerScaleSetMessage{
			{MessageID: 2},
			nil,
			{MessageID: 3, JobStartedMessages: []*scaleset.JobStarted{{}}},
		} {
			if err := r.scaler.Scale(context.Background(), m); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if got := len(r.runtime.Invocations()); got != 1 {
			t.Fatalf("%d runs, want 1", got)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.Scale(context.Background(), &scaleset.RunnerScaleSetMessage{MessageID: 4}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Invocations()); got != 2 {
			t.Fatalf("%d runs after the exit, want 2: the desired count stays 1", got)
		}
	})
}

func TestNothingStartsBeforeAnyStatistics(t *testing.T) {
	r := newRig(t, 2)
	for _, m := range []*scaleset.RunnerScaleSetMessage{nil, {}} {
		if err := r.scaler.Scale(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(r.runtime.Invocations()); got != 0 {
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
		if got := len(r.runtime.Invocations()); got != 1 {
			t.Fatalf("%d runs, want 1", got)
		}

		r.runtime.Exit(0)
		synctest.Wait()
		if got := r.scaler.Running(); got != 0 {
			t.Fatalf("Running = %d after the exit, want 0", got)
		}
		if err := r.scaler.Scale(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Invocations()); got != 1 {
			t.Fatalf("%d runs after the desired count was 0, want 1", got)
		}
	})
}

func TestTheJITConfigurationNeverReachesAnErrorOrALog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 4)
		// The failing runtime echoes its whole invocation, as a careless one could.
		r.runtime.fail = func(invocation containerspec.Invocation) error {
			if len(r.runtime.invocations) >= 1 {
				return fmt.Errorf("run failed: %v", invocation.Arguments)
			}
			return nil
		}
		var returned []error
		returned = append(returned, r.scaler.Scale(context.Background(), message(2, 1, 2)))

		r.configs.err = errors.New("configuration refused")
		returned = append(returned, r.scaler.Scale(context.Background(), message(3, 3)))
		r.configs.err = nil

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

func TestStartAndExitAreLoggedWithNameAndClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		if err := r.scaler.Scale(context.Background(), message(1, 1)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		name := argumentAfter(t, r.runtime.Invocations()[0].Arguments, "--name")
		r.runtime.Exit(0)
		synctest.Wait()

		logs := r.logs.String()
		for _, want := range []string{"runner started", "runner exited", name, "small"} {
			if !strings.Contains(logs, want) {
				t.Fatalf("log lacks %q:\n%s", want, logs)
			}
		}
		if got := strings.Count(logs, name); got != 2 {
			t.Fatalf("the runner name is logged %d times, want 2", got)
		}
	})
}

func TestRunningNeverExceedsTheDesiredCountOrThePlaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		steps := []struct {
			message *scaleset.RunnerScaleSetMessage
			exit    int
			want    int
		}{
			{message(1, 1), -1, 1},
			{message(5, 2, 3, 4, 5), -1, 3},
			{message(2), 0, 2},
			{nil, 1, 2},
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
		name := argumentAfter(t, r.runtime.Invocations()[0].Arguments, "--name")
		if want := "mac-mini-small-deadbeef"; name != want {
			t.Fatalf("--name = %q, want %q", name, want)
		}
	})
}

// testHostCPUs leaves 63 usable CPUs, more than any test of places needs.
const testHostCPUs = 64

const (
	leftoverA = "mac-mini-small-aaaaaaaa"
	leftoverB = "mac-mini-small-bbbbbbbb"
	leftoverC = "mac-mini-small-cccccccc"
)

func TestAdoptCountsTheLeftoverContainers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.leftovers = []string{leftoverA, leftoverB}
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
		if got := len(r.runtime.Invocations()); got != 0 {
			t.Fatalf("%d runs, want none", got)
		}
	})
}

func TestTheExitOfAnAdoptedContainerReleasesItsPlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.leftovers = []string{leftoverA, leftoverB}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		r.runtime.ExitAdopted(leftoverA)
		synctest.Wait()
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d after one exit, want 1", got)
		}
		if got := r.free(t); got != 2 {
			t.Fatalf("Free = %d after one exit, want 2", got)
		}
		r.runtime.ExitAdopted(leftoverB)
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
		r.runtime.leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := r.scaler.Scale(context.Background(), message(3)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := len(r.runtime.Invocations()); got != 1 {
			t.Fatalf("%d runs, want 1: the adopted runner holds the other place", got)
		}
		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
	})
}

func TestTheSurplusBeyondThePlacesIsStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 2)
		r.runtime.leftovers = []string{leftoverA, leftoverB, leftoverC}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		if got := r.scaler.Running(); got != 2 {
			t.Fatalf("Running = %d, want 2", got)
		}
		if got := r.free(t); got != 0 {
			t.Fatalf("Free = %d, want 0", got)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{leftoverC}) {
			t.Fatalf("Stop calls = %v, want [%s]", got, leftoverC)
		}
		if got := r.runtime.Waited(); !slices.Equal(got, []string{leftoverA, leftoverB}) {
			t.Fatalf("Wait calls = %v, want the two adopted names only", got)
		}
	})
}

func TestAStopFailureIsReturnedAfterTheRestIsAdopted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.runtime.leftovers = []string{leftoverA, leftoverB, leftoverC}
		boom := errors.New("podman rm failed")
		r.runtime.stopErr = map[string]error{leftoverB: boom}
		err := r.scaler.Adopt(context.Background())
		synctest.Wait()

		if !errors.Is(err, boom) {
			t.Fatalf("Adopt error = %v, want one wrapping %v", err, boom)
		}
		if !strings.Contains(err.Error(), leftoverB) {
			t.Fatalf("Adopt error = %q, want one naming %s", err, leftoverB)
		}
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{leftoverB, leftoverC}) {
			t.Fatalf("Stop calls = %v, want both surplus names", got)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
	})
}

func TestAListErrorIsReturnedAndNothingIsCounted(t *testing.T) {
	r := newRig(t, 2)
	boom := errors.New("podman ps failed")
	r.runtime.listErr = boom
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
		r.runtime.leftovers = []string{leftoverA, leftoverB}
		boom := errors.New("podman wait failed")
		r.runtime.waitErr = map[string]error{leftoverA: boom}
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
	r.runtime.leftovers = []string{leftoverA}
	r.runtime.waitErr = map[string]error{leftoverA: errors.New("gone")}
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
	r.scaler.config.Class.Name = "huge"
	r.runtime.leftovers = []string{leftoverA}
	err := r.scaler.Adopt(context.Background())
	if err == nil {
		t.Fatal("Adopt returned no error")
	}
	if got := r.runtime.Stopped(); len(got) != 0 {
		t.Fatalf("Stop calls = %v: a class without places is no surplus", got)
	}
}

func TestASecondAdoptAdoptsNothingTwice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.leftovers = []string{leftoverA, leftoverB}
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
		r.runtime.leftovers = []string{leftoverA}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		r.runtime.ExitAdopted(leftoverA)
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
		name := argumentAfter(t, r.runtime.Invocations()[0].Arguments, "--name")
		r.runtime.leftovers = []string{name}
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

func TestAdoptAndStopAreLoggedWithNameAndClass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		r.runtime.leftovers = []string{leftoverA, leftoverB}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		r.runtime.ExitAdopted(leftoverA)
		synctest.Wait()

		logs := r.logs.String()
		for _, want := range []string{
			`level=INFO msg="runner adopted" name=` + leftoverA + ` class=small`,
			`level=INFO msg="runner stopped" name=` + leftoverB + ` class=small`,
			`level=INFO msg="runner exited" name=` + leftoverA + ` class=small`,
		} {
			if !strings.Contains(logs, want) {
				t.Fatalf("logs lack %q:\n%s", want, logs)
			}
		}
		if got := strings.Count(logs, "runner adopted"); got != 1 {
			t.Fatalf("%d adopted records, want 1", got)
		}
	})
}

func argumentOf(t *testing.T, invocation containerspec.Invocation, flag string) string {
	t.Helper()
	return argumentAfter(t, invocation.Arguments, flag)
}

func TestStartPinsEachRunnerToTheLowestFreeCPUs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		if err := r.scaler.Scale(context.Background(), message(3, 1, 2, 3)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		invocations := r.runtime.Invocations()
		if len(invocations) != 3 {
			t.Fatalf("%d runs, want 3", len(invocations))
		}
		for i, want := range []string{"0", "1", "2"} {
			if got := argumentOf(t, invocations[i], "--cpuset-cpus"); got != want {
				t.Errorf("run %d: --cpuset-cpus = %q, want %q", i, got, want)
			}
		}
		// A released CPU is reused by the next runner.
		r.runtime.Exit(1)
		synctest.Wait()
		if err := r.scaler.Scale(context.Background(), message(3)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		invocations = r.runtime.Invocations()
		if got := argumentOf(t, invocations[3], "--cpuset-cpus"); got != "1" {
			t.Errorf("run after the exit: --cpuset-cpus = %q, want 1", got)
		}
	})
}

func TestAdoptTakesTheCPUsOfTheContainer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.leftovers = []string{leftoverA}
		r.runtime.cpusets = map[string][]int{leftoverA: {3}}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := r.scaler.Scale(context.Background(), message(3, 1, 2)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.runtime.Waited(); !slices.Equal(got, []string{leftoverA}) {
			t.Fatalf("Wait calls = %v, want the leftover", got)
		}
		invocations := r.runtime.Invocations()
		if len(invocations) != 2 {
			t.Fatalf("%d runs, want 2", len(invocations))
		}
		for i, want := range []string{"0", "1"} {
			if got := argumentOf(t, invocations[i], "--cpuset-cpus"); got != want {
				t.Errorf("run %d: --cpuset-cpus = %q, want %q", i, got, want)
			}
		}
		// The exits free CPUs 0 and 3; CPU 1 stays held.
		r.runtime.ExitAdopted(leftoverA)
		r.runtime.Exit(0)
		synctest.Wait()
		if err := r.scaler.Scale(context.Background(), message(3)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		invocations = r.runtime.Invocations()
		if len(invocations) != 4 {
			t.Fatalf("%d runs, want 4", len(invocations))
		}
		for i, want := range []string{"0", "2"} {
			if got := argumentOf(t, invocations[2+i], "--cpuset-cpus"); got != want {
				t.Errorf("run %d after the exits: --cpuset-cpus = %q, want %q", 2+i, got, want)
			}
		}
	})
}

func TestAdoptStopsAContainerWhoseCPUsConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 3)
		r.runtime.leftovers = []string{leftoverA, leftoverB}
		r.runtime.cpusets = map[string][]int{leftoverA: {2}, leftoverB: {2}}
		if err := r.scaler.Adopt(context.Background()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := r.runtime.Stopped(); !slices.Equal(got, []string{leftoverB}) {
			t.Fatalf("Stop calls = %v, want the second container", got)
		}
		if got := r.runtime.Waited(); !slices.Equal(got, []string{leftoverA}) {
			t.Fatalf("Wait calls = %v, want the first container", got)
		}
		if got := r.scaler.Running(); got != 1 {
			t.Fatalf("Running = %d, want 1", got)
		}
		if got := r.free(t); got != 2 {
			t.Fatalf("Free = %d, want 2", got)
		}
		if logs := r.logs.String(); !strings.Contains(logs, leftoverB) || !strings.Contains(logs, "taken") {
			t.Fatalf("logs %q do not name the container and the reason", logs)
		}
	})
}

func TestAdoptStopsAContainerWhoseCPUsAreUnreadable(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(*fakeRuntime)
		reason string
	}{
		{"error", func(f *fakeRuntime) { f.cpusetErr = map[string]error{leftoverA: errors.New("no cpuset")} }, "no cpuset"},
		{"wrong count", func(f *fakeRuntime) { f.cpusets = map[string][]int{leftoverA: {0, 1}} }, "got 2"},
		{"out of range", func(f *fakeRuntime) { f.cpusets = map[string][]int{leftoverA: {99}} }, "out of range"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, 3)
				r.runtime.leftovers = []string{leftoverA}
				c.setup(r.runtime)
				if err := r.scaler.Adopt(context.Background()); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if got := r.runtime.Stopped(); !slices.Equal(got, []string{leftoverA}) {
					t.Fatalf("Stop calls = %v, want the container", got)
				}
				if got := r.runtime.Waited(); len(got) != 0 {
					t.Fatalf("Wait calls = %v, want none", got)
				}
				if got := r.scaler.Running(); got != 0 {
					t.Fatalf("Running = %d, want 0", got)
				}
				if got := r.free(t); got != 3 {
					t.Fatalf("Free = %d, want 3", got)
				}
				if logs := r.logs.String(); !strings.Contains(logs, leftoverA) || !strings.Contains(logs, c.reason) {
					t.Fatalf("logs %q do not name the container and the reason %q", logs, c.reason)
				}
			})
		})
	}
}

func TestAdoptReportsAFailedStopOfAContainerWithUnreadableCPUs(t *testing.T) {
	r := newRig(t, 3)
	r.runtime.leftovers = []string{leftoverA}
	r.runtime.cpusetErr = map[string]error{leftoverA: errors.New("no cpuset")}
	r.runtime.stopErr = map[string]error{leftoverA: errors.New("stop refused")}
	err := r.scaler.Adopt(context.Background())
	if err == nil || !strings.Contains(err.Error(), leftoverA) {
		t.Fatalf("Adopt error = %v, want one naming the container", err)
	}
}
