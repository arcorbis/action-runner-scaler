package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

const (
	issuer        = "https://token.actions.githubusercontent.com"
	workflowSAN   = "https://github.com/" + repository + "/.github/workflows/release.yml@refs/heads/main"
	predicateType = "https://slsa.dev/provenance/v1"
)

// Policy is what a verified bundle must state.
type Policy struct {
	Issuer, SAN, PredicateType string
}

// ReleasePolicy returns the policy of the release workflow of the repository.
func ReleasePolicy() Policy {
	return Policy{Issuer: issuer, SAN: workflowSAN, PredicateType: predicateType}
}

// Sigstore verifies the GitHub build provenance of a binary against the Sigstore public-good trusted root.
type Sigstore struct {
	Client  *http.Client
	APIBase string
	// Version names the running binary in the User-Agent.
	Version string
	// Trust returns the trusted material.
	Trust func() (root.TrustedMaterial, error)
}

// TrustedRoot returns a loader of the public-good trusted root. The TUF client caches under cacheDir.
func TrustedRoot(cacheDir string) func() (root.TrustedMaterial, error) {
	return func() (root.TrustedMaterial, error) {
		options := tuf.DefaultOptions()
		options.CachePath = cacheDir
		trusted, err := root.FetchTrustedRootWithOptions(options)
		if err != nil {
			return nil, fmt.Errorf("fetch the trusted root: %w", err)
		}
		return trusted, nil
	}
}

// DefaultCacheDir returns the TUF cache directory of the current user.
func DefaultCacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find the cache directory: %w", err)
	}
	return filepath.Join(base, "action-runner-scaler", "tuf"), nil
}

// Verify accepts the digest when at least one attestation of the repository verifies.
func (s *Sigstore) Verify(ctx context.Context, digest string) error {
	raw, err := hex.DecodeString(digest)
	if err != nil || len(raw) != 32 {
		return fmt.Errorf("digest %q is not a sha256 hex string", digest)
	}
	c := fetcher{client: s.Client, agent: "action-runner-scaler/" + s.Version}
	resp, err := c.get(ctx, s.APIBase+"/repos/"+repository+"/attestations/sha256:"+digest)
	if err != nil {
		return fmt.Errorf("fetch the attestations: %w", err)
	}
	defer resp.Body.Close()
	var body struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body); err != nil {
		return fmt.Errorf("decode the attestations: %w", err)
	}
	if len(body.Attestations) == 0 {
		return errors.New("no attestation for the digest")
	}
	trusted, err := s.Trust()
	if err != nil {
		return err
	}
	want := ReleasePolicy()
	var failures []error
	for i, attestation := range body.Attestations {
		err := VerifyBundle(attestation.Bundle, raw, trusted, want)
		if err == nil {
			return nil
		}
		failures = append(failures, fmt.Errorf("attestation %d: %w", i, err))
	}
	return fmt.Errorf("no verified attestation: %w", errors.Join(failures...))
}

// VerifyBundle checks one bundle against the trusted material, the artifact digest and the policy.
func VerifyBundle(raw json.RawMessage, digest []byte, trusted root.TrustedMaterial, want Policy) error {
	var b bundle.Bundle
	if err := b.UnmarshalJSON(raw); err != nil {
		return fmt.Errorf("parse the bundle: %w", err)
	}
	verifier, err := verify.NewVerifier(trusted,
		verify.WithSignedCertificateTimestamps(1),
		verify.WithTransparencyLog(1),
		verify.WithObserverTimestamps(1))
	if err != nil {
		return fmt.Errorf("create the verifier: %w", err)
	}
	identity, err := verify.NewShortCertificateIdentity(want.Issuer, "", want.SAN, "")
	if err != nil {
		return fmt.Errorf("build the identity: %w", err)
	}
	result, err := verifier.Verify(&b, verify.NewPolicy(
		verify.WithArtifactDigest("sha256", digest),
		verify.WithCertificateIdentity(identity)))
	if err != nil {
		return err
	}
	if result.Statement == nil || result.Statement.PredicateType != want.PredicateType {
		return fmt.Errorf("predicate type is not %s", want.PredicateType)
	}
	return nil
}
