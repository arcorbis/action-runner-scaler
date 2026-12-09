// Package update replaces the running binary with a verified release of action-runner-scaler.
// It looks the release up, checks the SHA256SUMS line, verifies the build provenance attestation and installs the file atomically.
package update
