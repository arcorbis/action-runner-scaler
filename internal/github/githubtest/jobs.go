package githubtest

import (
	"context"
	"slices"
	"sync"
)

// Jobs acquires every job it is asked for and records each call. The zero value is ready to use.
type Jobs struct {
	// Err, when set, fails every call.
	Err error

	mu    sync.Mutex
	calls [][]int64
}

// AcquireJobs records the request IDs and returns them all, or Err.
func (f *Jobs) AcquireJobs(_ context.Context, requestIDs []int64) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(requestIDs))
	if f.Err != nil {
		return nil, f.Err
	}
	return requestIDs, nil
}

// Calls returns the request IDs of each call, in order.
func (f *Jobs) Calls() [][]int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}
