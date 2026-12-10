package capacity

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

// ErrFull is the error of a class that has no free place or no free CPU.
var ErrFull = errors.New("no free place")

// minimumHostCPUs is the smallest host: one CPU for the runners and one for the machine.
const minimumHostCPUs = 2

// Pool counts the runners of each size class against the maximum of the class and hands out the CPUs they are pinned to.
// The highest-numbered CPU of the host stays free for the machine.
type Pool struct {
	mu sync.Mutex
	// maximum is the number of places of each class; taken is the number held.
	maximum map[sizeclass.Name]int
	taken   map[sizeclass.Name]int
	// need is the number of CPUs of each class.
	need map[sizeclass.Name]int
	// held[i] is true while CPU i is held. Its length is the number of usable CPUs.
	held []bool
}

// ValidateLimits checks the classes and the maximum of each, without a host.
func ValidateLimits(limits map[sizeclass.Name]int) error {
	_, err := classNeeds(limits)
	return err
}

// classNeeds returns the CPUs of each class of the limits, or an error naming the class that is unknown or has a bad maximum.
func classNeeds(limits map[sizeclass.Name]int) (map[sizeclass.Name]int, error) {
	if len(limits) == 0 {
		return nil, errors.New("capacity limits are empty")
	}
	need := make(map[sizeclass.Name]int, len(limits))
	for name, maximum := range limits {
		class, err := sizeclass.Lookup(string(name))
		if err != nil {
			return nil, fmt.Errorf("capacity limit of class %q: %w", name, err)
		}
		if maximum < 1 {
			return nil, fmt.Errorf("capacity limit of class %q is %d, want at least 1", name, maximum)
		}
		need[name] = class.CPUs
	}
	return need, nil
}

// New returns a pool with the maximum of each class the host serves.
// cpus is the number of CPUs of the host. The classes at their maximum must fit the CPUs but the last.
func New(limits map[sizeclass.Name]int, cpus int) (*Pool, error) {
	need, err := classNeeds(limits)
	if err != nil {
		return nil, err
	}
	if cpus < minimumHostCPUs {
		return nil, fmt.Errorf("host has %d CPUs, want at least %d", cpus, minimumHostCPUs)
	}
	usable := cpus - 1
	total := 0
	for name, maximum := range limits {
		total += maximum * need[name]
	}
	if total > usable {
		return nil, fmt.Errorf("classes need %d CPUs, host has %d CPUs and %d are usable: one stays free for the machine", total, cpus, usable)
	}
	maxima := make(map[sizeclass.Name]int, len(limits))
	for name, maximum := range limits {
		maxima[name] = maximum
	}
	return &Pool{
		maximum: maxima,
		taken:   make(map[sizeclass.Name]int, len(limits)),
		need:    need,
		held:    make([]bool, usable),
	}, nil
}

// TryAcquire takes a place in the class and the lowest free CPUs, without waiting.
// It returns the CPUs, in ascending order, and the function that gives the place and the CPUs back.
// A class with no free place or too few free CPUs fails with an error wrapping ErrFull.
func (p *Pool) TryAcquire(class sizeclass.Name) (cpus []int, release func(), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.checkPlace(class); err != nil {
		return nil, nil, err
	}
	for i, held := range p.held {
		if len(cpus) == p.need[class] {
			break
		}
		if !held {
			cpus = append(cpus, i)
		}
	}
	if len(cpus) < p.need[class] {
		return nil, nil, fmt.Errorf("acquire %d CPUs of class %q: %w", p.need[class], class, ErrFull)
	}
	return p.take(class, cpus), p.releaser(class, cpus), nil
}

// TryAcquireCPUs takes a place in the class and exactly the CPUs given, which a running container already holds.
// The CPUs taken or no free place fail with an error wrapping ErrFull.
// A count other than the class's, a duplicate or an index out of range fails with another error.
func (p *Pool) TryAcquireCPUs(class sizeclass.Name, cpus []int) ([]int, func(), error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	need, ok := p.need[class]
	if !ok {
		return nil, nil, fmt.Errorf("size class %q is not served by this host", class)
	}
	if len(cpus) != need {
		return nil, nil, fmt.Errorf("class %q takes %d CPUs, got %d", class, need, len(cpus))
	}
	sorted := slices.Sorted(slices.Values(cpus))
	for i, cpu := range sorted {
		if cpu < 0 || cpu >= len(p.held) {
			return nil, nil, fmt.Errorf("CPU %d is out of range 0..%d", cpu, len(p.held)-1)
		}
		if i > 0 && sorted[i-1] == cpu {
			return nil, nil, fmt.Errorf("CPU %d is listed twice", cpu)
		}
	}
	if err := p.checkPlace(class); err != nil {
		return nil, nil, err
	}
	for _, cpu := range sorted {
		if p.held[cpu] {
			return nil, nil, fmt.Errorf("acquire CPU %d of class %q: it is taken: %w", cpu, class, ErrFull)
		}
	}
	return p.take(class, sorted), p.releaser(class, sorted), nil
}

// checkPlace fails with ErrFull when the class has no free place. The caller holds mu.
func (p *Pool) checkPlace(class sizeclass.Name) error {
	maximum, ok := p.maximum[class]
	if !ok {
		return fmt.Errorf("size class %q is not served by this host", class)
	}
	if p.taken[class] >= maximum {
		return fmt.Errorf("acquire a place of class %q: %w", class, ErrFull)
	}
	return nil
}

// take marks the place and the CPUs held, and returns the CPUs. The caller holds mu.
func (p *Pool) take(class sizeclass.Name, cpus []int) []int {
	p.taken[class]++
	for _, cpu := range cpus {
		p.held[cpu] = true
	}
	return cpus
}

// releaser returns the function that gives the place and the CPUs back, once.
func (p *Pool) releaser(class sizeclass.Name, cpus []int) func() {
	cpus = slices.Clone(cpus)
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.taken[class]--
			for _, cpu := range cpus {
				p.held[cpu] = false
			}
		})
	}
}

// Free returns the number of places of the class not taken.
func (p *Pool) Free(class sizeclass.Name) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	maximum, ok := p.maximum[class]
	if !ok {
		return 0, fmt.Errorf("size class %q is not served by this host", class)
	}
	return maximum - p.taken[class], nil
}
