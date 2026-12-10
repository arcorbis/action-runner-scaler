package podman

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// maxCPUIndex bounds an index of a cpuset, so that a range cannot grow without limit.
const maxCPUIndex = 4095

// parseCPUSet parses a cpuset such as `0`, `2,3,4`, `2-4` or `0-1,3` into sorted, distinct indices.
// An empty text, an empty item, a reversed range or a non-number is an error.
func parseCPUSet(text string) ([]int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("cpuset is empty")
	}
	var cpus []int
	for item := range strings.SplitSeq(text, ",") {
		first, last, isRange := strings.Cut(item, "-")
		low, err := parseCPU(first)
		if err != nil {
			return nil, fmt.Errorf("cpuset %q: %w", text, err)
		}
		high := low
		if isRange {
			if high, err = parseCPU(last); err != nil {
				return nil, fmt.Errorf("cpuset %q: %w", text, err)
			}
		}
		if high < low {
			return nil, fmt.Errorf("cpuset %q: range %s runs backward", text, item)
		}
		for cpu := low; cpu <= high; cpu++ {
			cpus = append(cpus, cpu)
		}
	}
	slices.Sort(cpus)
	return slices.Compact(cpus), nil
}

func parseCPU(text string) (int, error) {
	for _, character := range text {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("%q is not a CPU index", text)
		}
	}
	cpu, err := strconv.Atoi(text)
	if err != nil || cpu > maxCPUIndex {
		return 0, fmt.Errorf("%q is not a CPU index", text)
	}
	return cpu, nil
}
