package podman

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// parseLoad reads the load of /proc/loadavg followed by /proc/meminfo: the first field of the first line is the
// load average over one minute, and the MemAvailable line holds the available memory in KiB.
func parseLoad(output string) (runner.Load, error) {
	lines := strings.Split(output, "\n")
	fields := strings.Fields(lines[0])
	if len(fields) == 0 {
		return runner.Load{}, errors.New("no load average")
	}
	average, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return runner.Load{}, fmt.Errorf("parse the load average: %w", err)
	}
	for _, line := range lines[1:] {
		value, ok := strings.CutPrefix(line, memoryAvailableKey)
		if !ok {
			continue
		}
		parts := strings.Fields(value)
		if len(parts) == 0 {
			break
		}
		kibibytes, err := strconv.Atoi(parts[0])
		if err != nil {
			return runner.Load{}, fmt.Errorf("parse the available memory: %w", err)
		}
		return runner.Load{Average: average, AvailableMiB: kibibytes / kibibytesPerMiB}, nil
	}
	return runner.Load{}, errors.New("no available memory")
}
