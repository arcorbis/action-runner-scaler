// Package service manages the installed scaler: it writes the user service unit for launchd or systemd and replaces
// the running binary with a verified release. An update checks the SHA256SUMS line, verifies the build provenance
// attestation and installs the file atomically.
package service
