package runner

import (
	"errors"
	"fmt"
	"sync"
)

// ErrFull is the error of a class whose places are all taken.
var ErrFull = errors.New("no free place")

// Pool counts the runners of each class against a fixed maximum of the class. It serves the macos class, whose
// VMs share no budget with the containers.
type Pool struct {
	places map[ClassName]*places
}

type places struct {
	mu      sync.Mutex
	maximum int
	used    int
}

// NewPool returns a pool with the maximum of each class the host serves.
func NewPool(limits map[ClassName]int) (*Pool, error) {
	if len(limits) == 0 {
		return nil, errors.New("capacity limits are empty")
	}
	pool := &Pool{places: make(map[ClassName]*places, len(limits))}
	for class, maximum := range limits {
		if _, err := LookupClass(string(class)); err != nil {
			return nil, err
		}
		if maximum < 1 {
			return nil, fmt.Errorf("capacity limit of class %q is %d, want at least 1", class, maximum)
		}
		pool.places[class] = &places{maximum: maximum}
	}
	return pool, nil
}

// Want does nothing: the places of a class do not depend on the jobs that wait.
func (p *Pool) Want(ClassName, int) {}

// TryAcquire takes a place in the class without waiting and returns the function that gives it back.
// A full class fails with an error wrapping ErrFull.
func (p *Pool) TryAcquire(class ClassName) (release func(), err error) {
	return p.acquire(class, false)
}

// Adopt counts an existing runner even when the class is already full.
func (p *Pool) Adopt(class ClassName) (release func(), err error) {
	return p.acquire(class, true)
}

func (p *Pool) acquire(class ClassName, existing bool) (func(), error) {
	places, err := p.class(class)
	if err != nil {
		return nil, err
	}
	places.mu.Lock()
	defer places.mu.Unlock()
	if !existing && places.used >= places.maximum {
		return nil, fmt.Errorf("acquire a place of class %q: %w", class, ErrFull)
	}
	places.used++
	return sync.OnceFunc(func() {
		places.mu.Lock()
		defer places.mu.Unlock()
		places.used--
	}), nil
}

// Free returns the number of places of the class not taken.
func (p *Pool) Free(class ClassName) (int, error) {
	places, err := p.class(class)
	if err != nil {
		return 0, err
	}
	places.mu.Lock()
	defer places.mu.Unlock()
	return max(0, places.maximum-places.used), nil
}

func (p *Pool) class(class ClassName) (*places, error) {
	places, ok := p.places[class]
	if !ok {
		return nil, fmt.Errorf("size class %q is not served by this host", class)
	}
	return places, nil
}
