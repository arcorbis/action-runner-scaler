// Package tart runs each runner in a disposable macOS VM with the tart command: it clones the runner image, boots
// the clone, starts the runner over SSH with its JIT configuration on standard input, and deletes the VM afterwards.
package tart
