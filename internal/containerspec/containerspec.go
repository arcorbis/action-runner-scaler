package containerspec

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

// Request is what one runner container needs: its class, its image, its unique name and its JIT configuration.
type Request struct {
	Class      sizeclass.Class
	Image      string
	RunnerName string
	JITConfig  string
}

// Invocation is the arguments of `podman run` and the environment of the process that runs it.
// The JIT configuration travels in Environment only.
type Invocation struct {
	Arguments   []string
	Environment []string
}

// Build returns the invocation that starts the container of a request, or an error naming the datum that is missing or invalid.
func Build(request Request) (Invocation, error) {
	if err := validate(request); err != nil {
		return Invocation{}, err
	}
	class := request.Class
	arguments := []string{
		"run", "--rm",
		"--name", request.RunnerName,
		"--user", runnerUser,
		"--cap-drop", droppedCapability,
		"--security-opt", securityOption,
		"--cpus", strconv.Itoa(class.CPUs),
		"--memory", mebibytes(class.MemoryMiB),
		"--memory-swap", mebibytes(class.MemoryMiB),
		"--shm-size", mebibytes(class.ShmMiB),
		"--pids-limit", pidsLimit,
		"--log-driver", logDriver,
		"--log-opt", logMaximumSize,
		"--tmpfs", tmpfs(workDirectory, class.WorkMiB),
		"--tmpfs", tmpfs(temporaryDirectory, temporarySizeMiB),
		"--tmpfs", tmpfs(diagnosticsDirectory, diagnosticsSizeMiB),
		"--label", ClassLabel + "=" + string(class.Name),
		"--env", jitConfigVariable,
		"--env", pytestWorkersName + "=" + strconv.Itoa(class.CPUs),
		request.Image, runnerCommand, "run",
	}
	return Invocation{
		Arguments:   arguments,
		Environment: []string{jitConfigVariable + "=" + request.JITConfig},
	}, nil
}

func validate(request Request) error {
	if request.Class.Name == "" {
		return errors.New("size class is missing")
	}
	if request.Image == "" {
		return errors.New("image is missing")
	}
	if strings.HasPrefix(request.Image, "-") {
		return errors.New("image must not start with a dash")
	}
	if request.RunnerName == "" {
		return errors.New("runner name is missing")
	}
	if !validRunnerName(request.RunnerName) {
		return errors.New("runner name must start with a letter or digit and hold only letters, digits, dash, underscore and dot")
	}
	if request.JITConfig == "" {
		return errors.New("JIT configuration is missing")
	}
	return nil
}

func validRunnerName(name string) bool {
	if strings.HasPrefix(name, "-") {
		return false
	}
	for _, character := range name {
		if !strings.ContainsRune(runnerNameCharset, character) {
			return false
		}
	}
	return true
}

func mebibytes(amount int) string {
	return fmt.Sprintf("%dm", amount)
}

func tmpfs(directory string, sizeMiB int) string {
	return fmt.Sprintf("%s:%s,size=%dm", directory, tmpfsOptions, sizeMiB)
}
