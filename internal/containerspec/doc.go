// Package containerspec builds the Podman command line of one ephemeral runner container.
// The container root is writable so the runner can write its JIT files into /home/runner.
// The work and temporary directories live in the writable layer on the machine disk and go away with the container.
package containerspec
