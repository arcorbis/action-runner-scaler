// Package podman runs runner containers with the podman command: it builds the command line of one ephemeral
// container, runs, lists, waits for and removes containers, and starts the podman machine on demand.
// The container root is writable so the runner can write its JIT files into /home/runner.
// The work and temporary directories live in the writable layer on the machine disk and go away with the container.
package podman
