package runner

import (
	"errors"
	"fmt"
	"sync"
)

// ErrFull is the error of a class whose places are all taken.
var ErrFull = errors.New("no free place")

// Pool counts the runners of each size class against the maximum of the class.
type Pool struct {
	// places holds one channel per class. A taken place is an element in it.
	places map[ClassName]chan struct{}
}

// NewPool returns a pool with the maximum of each class the host serves.
func NewPool(limits map[ClassName]int) (*Pool, error) {
	if len(limits) == 0 {
		return nil, errors.New("capacity limits are empty")
	}
	places := make(map[ClassName]chan struct{}, len(limits))
	for class, maximum := range limits {
		if _, err := LookupClass(string(class)); err != nil {
			return nil, fmt.Errorf("capacity limit of class %q: %w", class, err)
		}
		if maximum < 1 {
			return nil, fmt.Errorf("capacity limit of class %q is %d, want at least 1", class, maximum)
		}
		places[class] = make(chan struct{}, maximum)
	}
	return &Pool{places: places}, nil
}

// TryAcquire takes a place in the class without waiting and returns the function that gives it back.
// A full class fails with an error wrapping ErrFull.
func (p *Pool) TryAcquire(class ClassName) (release func(), err error) {
	places, err := p.class(class)
	if err != nil {
		return nil, err
	}
	select {
	case places <- struct{}{}:
	default:
		return nil, fmt.Errorf("acquire a place of class %q: %w", class, ErrFull)
	}
	var once sync.Once
	return func() { once.Do(func() { <-places }) }, nil
}

// Free returns the number of places of the class not taken.
func (p *Pool) Free(class ClassName) (int, error) {
	places, err := p.class(class)
	if err != nil {
		return 0, err
	}
	return cap(places) - len(places), nil
}

func (p *Pool) class(class ClassName) (chan struct{}, error) {
	places, ok := p.places[class]
	if !ok {
		return nil, fmt.Errorf("size class %q is not served by this host", class)
	}
	return places, nil
}
