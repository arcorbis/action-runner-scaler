package scaler_test

import (
	"bytes"
	"sync"
)

// sentinel stands for a JIT configuration. It must never leave Environment.
const sentinel = "sentinel-jit-0f3a9c71"

// syncBuffer is a log destination safe for the exit goroutines.
type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}
