package podman

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Invocation is the arguments of `podman run` and the environment of the process that runs it.
// The JIT configuration travels in Environment only.
type Invocation struct {
	Arguments   []string
	Environment []string
}

// BuildInvocation returns the invocation that starts the container of a request, or an error naming the datum that is missing or invalid.
func BuildInvocation(request runner.Request) (Invocation, error) {
	if err := validate(request); err != nil {
		return Invocation{}, err
	}
	class := request.Class
	arguments := []string{
		"run", "--rm", "--sig-proxy=false",
		"--name", request.Name,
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
		"--tmpfs", tmpfs(diagnosticsDirectory, diagnosticsSizeMiB),
		"--label", ClassLabel + "=" + string(class.Name),
		"--env", jitConfigVariable,
		"--env", pytestWorkersName + "=" + strconv.Itoa(class.CPUs),
	}
	if class.BuildsImages {
		arguments = append(arguments, buildArguments()...)
	}
	if class.StartsContainers {
		arguments = append(arguments, startArguments()...)
	}
	arguments = append(arguments, request.Image, runnerCommand, "run")
	return Invocation{
		Arguments:   arguments,
		Environment: []string{jitConfigVariable + "=" + request.JITConfig},
	}, nil
}

// buildArguments returns what lets a job build an image inside its container. A job can become the root user of the
// container, so no user of the host is mapped there. The storage is an anonymous volume, removed with the container.
func buildArguments() []string {
	arguments := []string{"--userns", hiddenHostUser, "--volume", imageStorage}
	for _, capability := range buildCapabilities {
		arguments = append(arguments, "--cap-add", capability)
	}
	return arguments
}

// startArguments returns what lets a job start containers inside its container, besides buildArguments. The kernel lets
// a container mount its own /proc only where the outer one is not masked: the files that a mask hides stay closed,
// because no user of the runner container is a user of the host. The tunnel device gives the containers a network of their own.
func startArguments() []string {
	return []string{"--security-opt", visibleProc, "--device", tunnelDevice}
}

func validate(request runner.Request) error {
	if request.Class.Name == "" {
		return errors.New("size class is missing")
	}
	if request.Image == "" {
		return errors.New("image is missing")
	}
	if strings.HasPrefix(request.Image, "-") {
		return errors.New("image must not start with a dash")
	}
	if request.Name == "" {
		return errors.New("runner name is missing")
	}
	if !validRunnerName(request.Name) {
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
