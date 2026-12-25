package runner

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

const (
	// ReservationDelay is how long the oldest waiting job may wait before the allocator keeps the budget for it.
	ReservationDelay = 5 * time.Minute
	// valueWait is the wait that doubles the value of a job.
	valueWait = 2 * time.Minute
	// memoryUnitMiB is the unit of memory of the budget. The memory of every Podman class is a whole number of it.
	memoryUnitMiB = 1024
	bytesPerMiB   = 1 << 20
)

// The reasons of an allocation decision.
const (
	reasonPlanned    = "planned"
	reasonNotPlanned = "not_planned"
	reasonNoRoom     = "no_room"
	reasonReserved   = "reserved"
)

// Capacity is the CPUs and the memory that the Podman runners of a host take together.
type Capacity struct {
	CPUs      int
	MemoryGiB int
}

// Holds returns the number of runners of the class that fit in the capacity alone.
func (c Capacity) Holds(class Class) int {
	return budget{cpus: c.CPUs, memory: c.MemoryGiB}.holds(units(class))
}

// budget is an amount of CPUs and of memory units.
type budget struct {
	cpus, memory int
}

func units(class Class) budget {
	return budget{cpus: class.CPUs, memory: class.MemoryMiB / memoryUnitMiB}
}

func (b budget) holds(need budget) int {
	if need.cpus <= 0 || need.memory <= 0 {
		return 0
	}
	return max(0, min(b.cpus/need.cpus, b.memory/need.memory))
}

func (b budget) minus(other budget) budget {
	return budget{cpus: b.cpus - other.cpus, memory: b.memory - other.memory}
}

// AllocatorConfig holds what an Allocator needs. Capacity and Classes are required.
type AllocatorConfig struct {
	Capacity Capacity
	// Classes are the Podman classes that share the capacity.
	Classes []ClassName
	// Now is the clock of the waits. Nil reads the system clock.
	Now func() time.Time
	// Logger receives one DEBUG record per decision and one WARN record when a reservation starts. Nil discards them.
	Logger *slog.Logger
}

// Allocator shares one budget of CPUs and memory between the Podman classes of a host.
//
// Each class reports the number of its jobs that wait for a runner. At each request for a runner, the allocator
// chooses the jobs to start now: the set of waiting jobs that fits in the free budget with the highest total value.
// The value of a job is its share of the capacity, CPUs and memory added, multiplied by 1 plus its wait divided by
// two minutes, so a large job counts as much as the small jobs that take its place, and a job gains value as it waits.
// A request is granted when that set holds a job of its class. When the oldest waiting job has waited longer than
// ReservationDelay, only its class may start a runner, so the budget frees up for it.
//
// The scaler sees counts of jobs, not the jobs themselves. Each new job of a class is stamped when the allocator
// first sees the count of the class rise, and a fall of the count, or a runner granted, removes the oldest stamp.
// The wait of a job is the age of its stamp.
type Allocator struct {
	mu       sync.Mutex
	capacity budget
	classes  map[ClassName]Class
	// order lists the served classes from the smallest to the largest, which breaks ties.
	order []ClassName
	used  budget
	// running counts the runners of each class that hold a part of the budget, from their grant to their exit.
	running map[ClassName]int
	// waiting holds a stamp per waiting job of each class, the oldest first.
	waiting map[ClassName][]time.Time
	// reserved is the class of the reservation in force at the last decision, or empty.
	reserved    ClassName
	subscribers map[*chan struct{}]struct{}
	now         func() time.Time
	logger      *slog.Logger
}

// NewAllocator returns an allocator, or an error naming what is invalid. A class whose single runner does not fit in
// the capacity is refused.
func NewAllocator(config AllocatorConfig) (*Allocator, error) {
	if config.Capacity.CPUs < 1 {
		return nil, fmt.Errorf("capacity has %d CPUs, want at least 1", config.Capacity.CPUs)
	}
	if config.Capacity.MemoryGiB < 1 {
		return nil, fmt.Errorf("capacity has %d GiB of memory, want at least 1", config.Capacity.MemoryGiB)
	}
	if len(config.Classes) == 0 {
		return nil, errors.New("no class shares the capacity")
	}
	a := &Allocator{
		capacity:    budget{cpus: config.Capacity.CPUs, memory: config.Capacity.MemoryGiB},
		classes:     make(map[ClassName]Class, len(config.Classes)),
		running:     map[ClassName]int{},
		waiting:     map[ClassName][]time.Time{},
		subscribers: map[*chan struct{}]struct{}{},
		now:         config.Now,
		logger:      config.Logger,
	}
	if a.now == nil {
		a.now = time.Now
	}
	if a.logger == nil {
		a.logger = slog.New(slog.DiscardHandler)
	}
	for _, name := range config.Classes {
		class, err := LookupClass(string(name))
		if err != nil {
			return nil, err
		}
		if class.Backend != BackendPodman {
			return nil, fmt.Errorf("class %q runs on the %s backend, not in a container", name, class.Backend)
		}
		if _, found := a.classes[name]; found {
			return nil, fmt.Errorf("class %q is listed twice", name)
		}
		if config.Capacity.Holds(class) < 1 {
			return nil, fmt.Errorf("class %q needs %d CPUs and %d GiB, more than the capacity of %d CPUs and %d GiB",
				name, class.CPUs, class.MemoryMiB/memoryUnitMiB, config.Capacity.CPUs, config.Capacity.MemoryGiB)
		}
		a.classes[name] = class
	}
	for _, class := range Classes() {
		if _, ok := a.classes[class.Name]; ok {
			a.order = append(a.order, class.Name)
		}
	}
	return a, nil
}

func (a *Allocator) class(name ClassName) (Class, error) {
	class, ok := a.classes[name]
	if !ok {
		return Class{}, fmt.Errorf("size class %q is not served by this host", name)
	}
	return class, nil
}

// Want records the number of jobs of the class that wait for a runner. A change wakes the subscribers, since the
// choice of the jobs to start may change with it. An unserved class is ignored.
func (a *Allocator) Want(name ClassName, waiting int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.classes[name]; !ok {
		return
	}
	stamps := a.waiting[name]
	waiting = max(0, waiting)
	switch {
	case waiting > len(stamps):
		now := a.now()
		for range waiting - len(stamps) {
			stamps = append(stamps, now)
		}
	case waiting < len(stamps):
		stamps = slices.Clone(stamps[len(stamps)-waiting:])
	default:
		return
	}
	a.waiting[name] = stamps
	a.notify()
}

// TryAcquire grants a runner of the class without waiting and returns the function that gives its resources back.
// A class whose runner does not fit, is not among the jobs to start now, or yields to a reservation fails with an
// error wrapping ErrFull.
func (a *Allocator) TryAcquire(name ClassName) (release func(), err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	class, err := a.class(name)
	if err != nil {
		return nil, err
	}
	reason := a.decide(name)
	free := a.capacity.minus(a.used)
	a.logger.Debug("capacity decided", logging.Event(logging.EventCapacityDecided),
		slog.String(logging.AttributeClass, string(name)),
		slog.Bool(logging.AttributeCapacityGranted, reason == reasonPlanned),
		slog.String(logging.AttributeCapacityReason, reason),
		slog.Int(logging.AttributeCapacityFreeCPUs, free.cpus),
		slog.Int64(logging.AttributeCapacityFreeMemory, int64(free.memory)*memoryUnitMiB*bytesPerMiB))
	if reason != reasonPlanned {
		return nil, fmt.Errorf("acquire a runner of class %q: %s: %w", name, reason, ErrFull)
	}
	if stamps := a.waiting[name]; len(stamps) > 0 {
		a.waiting[name] = stamps[1:]
	}
	release = a.take(class)
	a.notify()
	return release, nil
}

// Adopt counts an existing runner of the class even when the budget is already spent.
func (a *Allocator) Adopt(name ClassName) (release func(), err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	class, err := a.class(name)
	if err != nil {
		return nil, err
	}
	return a.take(class), nil
}

// take counts the resources of a runner of the class. The caller holds mu.
func (a *Allocator) take(class Class) func() {
	need := units(class)
	a.used.cpus += need.cpus
	a.used.memory += need.memory
	a.running[class.Name]++
	return sync.OnceFunc(func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.used = a.used.minus(need)
		a.running[class.Name]--
		a.notify()
	})
}

// Free returns the number of runners of the class that fit in the budget left.
func (a *Allocator) Free(name ClassName) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	class, err := a.class(name)
	if err != nil {
		return 0, err
	}
	return a.capacity.minus(a.used).holds(units(class)), nil
}

// Room returns the number of runners of the class that hold a part of the budget, and the number that still fit in the
// budget left. Both are zero for an unserved class.
func (a *Allocator) Room(name ClassName) (running, free int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	class, ok := a.classes[name]
	if !ok {
		return 0, 0
	}
	return a.running[name], a.capacity.minus(a.used).holds(units(class))
}

// Subscribe returns a channel that receives a signal after each release, grant and change of demand, and the
// function that ends the subscription. Signals that the subscriber has not read yet merge into one.
func (a *Allocator) Subscribe() (<-chan struct{}, func()) {
	wakes := make(chan struct{}, 1)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.subscribers[&wakes] = struct{}{}
	return wakes, sync.OnceFunc(func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.subscribers, &wakes)
	})
}

// notify signals each subscriber without blocking. The caller holds mu.
func (a *Allocator) notify() {
	for wakes := range a.subscribers {
		select {
		case *wakes <- struct{}{}:
		default:
		}
	}
}

// decide returns the reason to grant or refuse a runner of the class now. The caller holds mu.
func (a *Allocator) decide(name ClassName) string {
	now := a.now()
	free := a.capacity.minus(a.used)
	fits := free.holds(units(a.classes[name])) > 0
	if oldest, since, ok := a.oldest(); ok && now.Sub(since) > ReservationDelay {
		if a.reserved != oldest {
			a.logger.Warn("capacity reserved for the oldest waiting job", logging.Event(logging.EventCapacityReserved),
				slog.String(logging.AttributeClass, string(oldest)),
				logging.Seconds(logging.AttributeCapacityWait, now.Sub(since)))
			a.reserved = oldest
		}
		if oldest != name {
			return reasonReserved
		}
		if !fits {
			return reasonNoRoom
		}
		return reasonPlanned
	}
	a.reserved = ""
	if !fits {
		return reasonNoRoom
	}
	if a.plan(now, free, name)[name] == 0 {
		return reasonNotPlanned
	}
	return reasonPlanned
}

// oldest returns the class of the job that has waited the longest, and since when it waits.
func (a *Allocator) oldest() (ClassName, time.Time, bool) {
	var (
		class ClassName
		since time.Time
		found bool
	)
	for _, name := range a.order {
		if stamps := a.waiting[name]; len(stamps) > 0 && (!found || stamps[0].Before(since)) {
			class, since, found = name, stamps[0], true
		}
	}
	return class, since, found
}

// item is one waiting job for the plan.
type item struct {
	class ClassName
	need  budget
	value float64
}

// plan returns how many jobs of each class to start in the free budget: the set of waiting jobs of the highest
// total value that fits. A class that asks with no job recorded counts one job that has not waited.
// It solves the two-dimensional 0/1 knapsack exactly by dynamic programming over CPUs and memory units.
func (a *Allocator) plan(now time.Time, free budget, asking ClassName) map[ClassName]int {
	var items []item
	for _, name := range a.order {
		class := a.classes[name]
		need := units(class)
		stamps := a.waiting[name]
		if name == asking && len(stamps) == 0 {
			stamps = []time.Time{now}
		}
		share := float64(need.cpus)/float64(a.capacity.cpus) + float64(need.memory)/float64(a.capacity.memory)
		for _, since := range stamps[:min(len(stamps), free.holds(need))] {
			items = append(items, item{class: name, need: need, value: share * (1 + float64(now.Sub(since))/float64(valueWait))})
		}
	}
	width := free.memory + 1
	cells := (free.cpus + 1) * width
	best := make([]float64, cells)
	// taken[i][cell] reports whether item i is in the best set of the budget of cell over items 0 to i.
	taken := make([][]bool, len(items))
	for i, it := range items {
		taken[i] = make([]bool, cells)
		for cpus := free.cpus; cpus >= it.need.cpus; cpus-- {
			for memory := free.memory; memory >= it.need.memory; memory-- {
				cell := cpus*width + memory
				if with := best[cell-it.need.cpus*width-it.need.memory] + it.value; with > best[cell] {
					best[cell] = with
					taken[i][cell] = true
				}
			}
		}
	}
	counts := map[ClassName]int{}
	cpus, memory := free.cpus, free.memory
	for i := len(items) - 1; i >= 0; i-- {
		if taken[i][cpus*width+memory] {
			counts[items[i].class]++
			cpus -= items[i].need.cpus
			memory -= items[i].need.memory
		}
	}
	return counts
}
