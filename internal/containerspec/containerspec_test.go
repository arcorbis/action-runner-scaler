package containerspec

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

const (
	testImage  = "registry.example/runner@sha256:0000"
	testName   = "host-small-ab12cd"
	testSecret = "jit-config-value"
)

func request(t *testing.T, class string) Request {
	t.Helper()
	found, err := sizeclass.Lookup(class)
	if err != nil {
		t.Fatal(err)
	}
	cpus := make([]int, found.CPUs)
	for i := range cpus {
		cpus[i] = i
	}
	return Request{Class: found, Image: testImage, RunnerName: testName, JITConfig: testSecret, CPUs: cpus}
}

func build(t *testing.T, class string) Invocation {
	t.Helper()
	invocation, err := Build(request(t, class))
	if err != nil {
		t.Fatalf("Build(%s): %v", class, err)
	}
	return invocation
}

func valueAfter(arguments []string, flag string) string {
	index := slices.Index(arguments, flag)
	if index < 0 || index+1 >= len(arguments) {
		return ""
	}
	return arguments[index+1]
}

func TestBuildLimitsTheContainerToItsClass(t *testing.T) {
	cases := []struct {
		class  string
		cpus   string
		memory string
		shm    string
	}{
		{"small", "1", "2048m", "256m"},
		{"medium", "3", "5120m", "1024m"},
		{"large", "4", "8192m", "2048m"},
	}
	for _, c := range cases {
		t.Run(c.class, func(t *testing.T) {
			arguments := build(t, c.class).Arguments
			if got := valueAfter(arguments, "--cpus"); got != c.cpus {
				t.Errorf("--cpus = %q, want %q", got, c.cpus)
			}
			if got := valueAfter(arguments, "--memory"); got != c.memory {
				t.Errorf("--memory = %q, want %q", got, c.memory)
			}
			if got := valueAfter(arguments, "--memory-swap"); got != c.memory {
				t.Errorf("--memory-swap = %q, want %q", got, c.memory)
			}
			if got := valueAfter(arguments, "--shm-size"); got != c.shm {
				t.Errorf("--shm-size = %q, want %q", got, c.shm)
			}
		})
	}
}

func TestBuildAllowsExecutionInEveryTmpfs(t *testing.T) {
	for _, class := range sizeclass.All() {
		arguments := build(t, string(class.Name)).Arguments
		mounts := 0
		for index, argument := range arguments {
			if argument != "--tmpfs" || index+1 >= len(arguments) {
				continue
			}
			mounts++
			value := arguments[index+1]
			_, options, found := strings.Cut(value, ":")
			if !found {
				t.Errorf("%s: tmpfs %q has no options", class.Name, value)
				continue
			}
			list := strings.Split(options, ",")
			if !slices.Contains(list, "exec") {
				t.Errorf("%s: tmpfs %q does not allow execution", class.Name, value)
			}
			if !slices.Contains(list, "nosuid") {
				t.Errorf("%s: tmpfs %q allows set-user-ID files", class.Name, value)
			}
			if !slices.Contains(list, "mode=1777") {
				t.Errorf("%s: tmpfs %q is not writable by the runner user", class.Name, value)
			}
			if slices.Contains(list, "noexec") {
				t.Errorf("%s: tmpfs %q forbids execution", class.Name, value)
			}
		}
		if mounts != 1 {
			t.Errorf("%s: %d tmpfs mounts, want 1", class.Name, mounts)
		}
	}
}

func tmpfsTargets(arguments []string) []string {
	var targets []string
	for index, argument := range arguments {
		if argument != "--tmpfs" || index+1 >= len(arguments) {
			continue
		}
		target, _, _ := strings.Cut(arguments[index+1], ":")
		targets = append(targets, target)
	}
	return targets
}

func TestBuildKeepsTheWorkAndTemporaryDirectoriesOnTheContainerDisk(t *testing.T) {
	for _, class := range sizeclass.All() {
		for _, target := range tmpfsTargets(build(t, string(class.Name)).Arguments) {
			if target == "/home/runner/_work" || target == "/tmp" {
				t.Errorf("%s: %s is a tmpfs, so it counts against the memory limit", class.Name, target)
			}
		}
	}
}

func TestBuildKeepsASmallDiagnosticsTmpfs(t *testing.T) {
	for _, class := range sizeclass.All() {
		arguments := build(t, string(class.Name)).Arguments
		want := "/home/runner/_diag:rw,exec,nosuid,mode=1777,size=64m"
		if !slices.Contains(arguments, want) {
			t.Errorf("%s: no tmpfs %q in %v", class.Name, want, arguments)
		}
		if got := tmpfsTargets(arguments); !slices.Equal(got, []string{"/home/runner/_diag"}) {
			t.Errorf("%s: tmpfs targets = %v, want only _diag", class.Name, got)
		}
	}
}

func TestBuildHardensTheContainer(t *testing.T) {
	arguments := build(t, "small").Arguments
	if got := valueAfter(arguments, "--log-driver"); got != "k8s-file" {
		t.Errorf("--log-driver = %q, want k8s-file", got)
	}
	if got := valueAfter(arguments, "--cap-drop"); got != "ALL" {
		t.Errorf("--cap-drop = %q, want ALL", got)
	}
	if got := valueAfter(arguments, "--security-opt"); got != "no-new-privileges" {
		t.Errorf("--security-opt = %q, want no-new-privileges", got)
	}
	if got := valueAfter(arguments, "--user"); got != "runner" {
		t.Errorf("--user = %q, want runner", got)
	}
	if got := valueAfter(arguments, "--pids-limit"); got != "2048" {
		t.Errorf("--pids-limit = %q, want 2048", got)
	}
	if got := valueAfter(arguments, "--log-opt"); got != "max-size=10m" {
		t.Errorf("--log-opt = %q, want max-size=10m", got)
	}
	if !slices.Contains(arguments, "--rm") {
		t.Error("the container outlives its job")
	}
}

func TestBuildKeepsTheRootWritable(t *testing.T) {
	for _, argument := range build(t, "small").Arguments {
		if strings.HasPrefix(argument, "--read-only") {
			t.Errorf("argument %q must be omitted for a writable root", argument)
		}
	}
}

func TestBuildGivesTheContainerNoWayOutOfItsSandbox(t *testing.T) {
	forbidden := []string{
		"-v", "--volume", "--mount", "-p", "--publish", "-P", "--publish-all",
		"--privileged", "--cap-add", "--device", "--pid", "--ipc", "--uts", "--userns",
		"--security-opt=seccomp=unconfined", "--security-opt=label=disable",
	}
	for _, class := range sizeclass.All() {
		arguments := build(t, string(class.Name)).Arguments
		for _, argument := range arguments {
			if slices.Contains(forbidden, argument) {
				t.Errorf("%s: argument %q opens the sandbox", class.Name, argument)
			}
			if strings.Contains(argument, ".sock") || strings.HasPrefix(argument, "/var/run") || strings.HasPrefix(argument, "/run/") {
				t.Errorf("%s: argument %q reaches an engine socket", class.Name, argument)
			}
		}
		if got := valueAfter(arguments, "--network"); got != "" {
			t.Errorf("%s: --network = %q, want the default", class.Name, got)
		}
	}
}

func TestBuildNamesTheContainerAfterTheRunner(t *testing.T) {
	arguments := build(t, "small").Arguments
	if got := valueAfter(arguments, "--name"); got != testName {
		t.Errorf("--name = %q, want %q", got, testName)
	}
}

func TestBuildStartsWithRun(t *testing.T) {
	arguments := build(t, "small").Arguments
	if arguments[0] != "run" {
		t.Errorf("first argument = %q, want run", arguments[0])
	}
}

func TestBuildEndsWithTheImageAndRunnerCommand(t *testing.T) {
	arguments := build(t, "small").Arguments
	want := []string{testImage, "/home/runner/bin/Runner.Listener", "run"}
	if len(arguments) < len(want) || !slices.Equal(arguments[len(arguments)-len(want):], want) {
		t.Errorf("arguments must end with the image followed by %s %s", want[1], want[2])
	}
}

func TestBuildKeepsTheJITConfigurationOutOfTheArguments(t *testing.T) {
	invocation := build(t, "small")
	for _, argument := range invocation.Arguments {
		if strings.Contains(argument, testSecret) {
			t.Fatalf("argument %q holds the JIT configuration", argument)
		}
	}
	if !slices.Contains(invocation.Arguments, "ACTIONS_RUNNER_INPUT_JITCONFIG") {
		t.Error("the container is not told to read the JIT configuration from the environment")
	}
	if got := valueAfter(invocation.Arguments, "--env"); got == "" {
		t.Error("no --env flag")
	}
	if want := "ACTIONS_RUNNER_INPUT_JITCONFIG=" + testSecret; !slices.Contains(invocation.Environment, want) {
		t.Errorf("environment = %v, want it to hold the JIT configuration", invocation.Environment)
	}
}

func TestBuildGivesPytestOneWorkerPerCPU(t *testing.T) {
	arguments := build(t, "medium").Arguments
	if !slices.Contains(arguments, "PYTEST_XDIST_AUTO_NUM_WORKERS=3") {
		t.Errorf("no worker count in %v", arguments)
	}
}

func TestBuildLabelsTheContainerWithItsClass(t *testing.T) {
	arguments := build(t, "large").Arguments
	if !slices.Contains(arguments, "action-runner-scaler.class=large") {
		t.Errorf("no class label in %v", arguments)
	}
}

func TestBuildRefusesAMissingDatum(t *testing.T) {
	cases := []struct {
		field  string
		change func(*Request)
	}{
		{"image", func(r *Request) { r.Image = "" }},
		{"runner name", func(r *Request) { r.RunnerName = "" }},
		{"JIT configuration", func(r *Request) { r.JITConfig = "" }},
		{"size class", func(r *Request) { r.Class = sizeclass.Class{} }},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			r := request(t, "small")
			c.change(&r)
			_, err := Build(r)
			if err == nil || !strings.Contains(err.Error(), c.field) {
				t.Fatalf("error = %v, want one naming %q", err, c.field)
			}
		})
	}
}

func TestBuildRefusesARunnerNameThatCouldBecomeAFlag(t *testing.T) {
	for _, name := range []string{"--privileged", "a b", "a/b", "-x", "name;rm", "é"} {
		r := request(t, "small")
		r.RunnerName = name
		if _, err := Build(r); err == nil {
			t.Errorf("Build accepted the runner name %q", name)
		}
	}
}

func TestBuildRefusesAnImageThatCouldBecomeAFlag(t *testing.T) {
	r := request(t, "small")
	r.Image = "--privileged"
	if _, err := Build(r); err == nil {
		t.Error("Build accepted an image written as a flag")
	}
}

func TestBuildErrorsNeverQuoteTheJITConfiguration(t *testing.T) {
	r := request(t, "small")
	r.RunnerName = "bad name"
	_, err := Build(r)
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), testSecret) {
		t.Fatalf("error %q quotes the JIT configuration", err)
	}
}

func TestBuildPinsTheContainerToItsCPUs(t *testing.T) {
	cases := []struct {
		class string
		cpus  []int
		want  string
	}{
		{"small", []int{0}, "0"},
		{"small", []int{4}, "4"},
		{"medium", []int{2, 3, 4}, "2,3,4"},
		{"medium", []int{0, 2, 5}, "0,2,5"},
		{"large", []int{1, 2, 3, 4}, "1,2,3,4"},
	}
	for _, c := range cases {
		t.Run(c.class+" "+c.want, func(t *testing.T) {
			r := request(t, c.class)
			r.CPUs = c.cpus
			invocation, err := Build(r)
			if err != nil {
				t.Fatal(err)
			}
			if got := valueAfter(invocation.Arguments, "--cpuset-cpus"); got != c.want {
				t.Errorf("--cpuset-cpus = %q, want %q", got, c.want)
			}
			if got := valueAfter(invocation.Arguments, "--cpus"); got != strconv.Itoa(r.Class.CPUs) {
				t.Errorf("--cpus = %q, want it kept", got)
			}
		})
	}
}

func TestBuildRefusesAnInvalidCPUList(t *testing.T) {
	cases := []struct {
		name  string
		class string
		cpus  []int
	}{
		{"missing", "small", nil},
		{"too few", "medium", []int{0, 1}},
		{"too many", "small", []int{0, 1}},
		{"duplicate", "medium", []int{1, 1, 2}},
		{"negative", "small", []int{-1}},
		{"negative among others", "medium", []int{-1, 0, 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := request(t, c.class)
			r.CPUs = c.cpus
			_, err := Build(r)
			if err == nil || !strings.Contains(err.Error(), "CPU") {
				t.Fatalf("error = %v, want one naming the CPUs", err)
			}
		})
	}
}
