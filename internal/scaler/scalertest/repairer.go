package scalertest

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// Repairer records the class, the image and the deadline of each repair. The zero value is ready to use.
type Repairer struct {
	mu        sync.Mutex
	classes   []runner.ClassName
	images    []string
	deadlines []time.Time
}

// Repair records the class, the image and the deadline of ctx, or the zero time when ctx has none.
func (f *Repairer) Repair(ctx context.Context, class runner.ClassName, image string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	deadline, _ := ctx.Deadline()
	f.classes = append(f.classes, class)
	f.images = append(f.images, image)
	f.deadlines = append(f.deadlines, deadline)
}

// Classes returns the class of each repair, in order.
func (f *Repairer) Classes() []runner.ClassName {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.classes)
}

// Images returns the image of each repair, in order.
func (f *Repairer) Images() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.images)
}

// Deadlines returns the deadline of each repair, in order.
func (f *Repairer) Deadlines() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deadlines)
}
