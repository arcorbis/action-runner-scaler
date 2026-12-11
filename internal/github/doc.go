// Package github opens the GitHub client of the scaler, its message sessions and listeners, and creates or reuses
// the organization scale set of each size class of a host. It hands the listener messages to the scaler
// issues the JIT configurations of its runners and removes the runners that took no job.
package github
