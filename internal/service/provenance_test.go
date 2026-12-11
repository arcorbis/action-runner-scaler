package service_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"

	"github.com/arcorbis/action-runner-scaler/internal/service"
)

// The release signs three assets with one statement. The fixtures hold the real attestation of the darwin_arm64 asset of v1.0.0 and the public-good trusted root.
const (
	fixtureDigest = "d9186d6e4a8120dd957c4d2ec49c133ffdaab78c14fd397fc8f048b59a7d2732"
	wrongDigest   = "0000000000000000000000000000000000000000000000000000000000000000"
)

func fixtureTrust(t *testing.T) func() (root.TrustedMaterial, error) {
	t.Helper()
	trusted, err := root.NewTrustedRootFromPath("testdata/trusted_root.json")
	if err != nil {
		t.Fatal(err)
	}
	return func() (root.TrustedMaterial, error) { return trusted, nil }
}

func fixtureAttestation(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/attestation_darwin_arm64.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// attestationServer serves body for the digest and 404 otherwise.
func attestationServer(t *testing.T, digest string, body []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != testRepo+"/attestations/sha256:"+digest {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func sigstoreFor(t *testing.T, server *httptest.Server) *service.Sigstore {
	return &service.Sigstore{Client: server.Client(), APIBase: server.URL, Version: "v1.0.0", Trust: fixtureTrust(t)}
}

func TestSigstoreVerifiesTheRealAttestation(t *testing.T) {
	server := attestationServer(t, fixtureDigest, fixtureAttestation(t))
	if err := sigstoreFor(t, server).Verify(context.Background(), fixtureDigest); err != nil {
		t.Fatal(err)
	}
}

func TestSigstoreRefusals(t *testing.T) {
	good := fixtureAttestation(t)
	var response struct {
		Attestations []map[string]json.RawMessage `json:"attestations"`
	}
	if err := json.Unmarshal(good, &response); err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(good), `"sig":"`, `"sig":"AAAA`, 1)
	if tampered == string(good) {
		t.Fatal("fixture has no signature field to tamper with")
	}
	twice := func(first, second string) []byte {
		var one map[string]json.RawMessage
		var two map[string]json.RawMessage
		var a, b struct {
			Attestations []map[string]json.RawMessage `json:"attestations"`
		}
		_ = json.Unmarshal([]byte(first), &a)
		_ = json.Unmarshal([]byte(second), &b)
		one, two = a.Attestations[0], b.Attestations[0]
		out, _ := json.Marshal(map[string]any{"attestations": []any{one, two}})
		return out
	}

	tests := []struct {
		name   string
		digest string
		body   []byte
		want   string
	}{
		{"wrong digest", wrongDigest, good, "no verified"},
		{"tampered bundle", fixtureDigest, []byte(tampered), "no verified"},
		{"no attestation", fixtureDigest, []byte(`{"attestations":[]}`), "no attestation"},
		{"malformed response", fixtureDigest, []byte(`{`), "attestation"},
		{"malformed bundle", fixtureDigest, []byte(`{"attestations":[{"bundle":{"x":1}}]}`), "no verified"},
		{"invalid digest", "xyz", good, "digest"},
		{"short digest", "ab", good, "digest"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := attestationServer(t, tt.digest, tt.body)
			err := sigstoreFor(t, server).Verify(context.Background(), tt.digest)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}

	t.Run("one good bundle among bad ones", func(t *testing.T) {
		server := attestationServer(t, fixtureDigest, twice(tampered, string(good)))
		if err := sigstoreFor(t, server).Verify(context.Background(), fixtureDigest); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("only bad bundles", func(t *testing.T) {
		server := attestationServer(t, fixtureDigest, twice(tampered, tampered))
		if err := sigstoreFor(t, server).Verify(context.Background(), fixtureDigest); err == nil {
			t.Error("tampered bundles accepted")
		}
	})
	t.Run("trusted material fails", func(t *testing.T) {
		server := attestationServer(t, fixtureDigest, good)
		s := sigstoreFor(t, server)
		s.Trust = func() (root.TrustedMaterial, error) { return nil, os.ErrNotExist }
		if err := s.Verify(context.Background(), fixtureDigest); err == nil {
			t.Error("missing trusted material accepted")
		}
	})
	t.Run("server error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) }))
		t.Cleanup(server.Close)
		if err := sigstoreFor(t, server).Verify(context.Background(), fixtureDigest); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("error = %v, want the status", err)
		}
	})
}

func TestVerifyBundlePolicy(t *testing.T) {
	var response struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	if err := json.Unmarshal(fixtureAttestation(t), &response); err != nil {
		t.Fatal(err)
	}
	bundle := response.Attestations[0].Bundle
	digest, _ := hex.DecodeString(fixtureDigest)
	trusted, err := fixtureTrust(t)()
	if err != nil {
		t.Fatal(err)
	}
	good := service.ReleasePolicy()
	if err := service.VerifyBundle(bundle, digest, trusted, good); err != nil {
		t.Fatalf("good policy: %v", err)
	}
	other, _ := hex.DecodeString(wrongDigest)
	if err := service.VerifyBundle(bundle, other, trusted, good); err == nil {
		t.Error("wrong digest accepted")
	}
	for name, mutate := range map[string]func(*service.Policy){
		"wrong issuer":         func(p *service.Policy) { p.Issuer = "https://token.actions.githubusercontent.com.example" },
		"wrong SAN":            func(p *service.Policy) { p.SAN = strings.Replace(p.SAN, "refs/heads/main", "refs/heads/other", 1) },
		"SAN is a prefix":      func(p *service.Policy) { p.SAN = strings.TrimSuffix(p.SAN, "main") },
		"wrong predicate type": func(p *service.Policy) { p.PredicateType = "https://slsa.dev/provenance/v0.2" },
	} {
		p := good
		mutate(&p)
		if err := service.VerifyBundle(bundle, digest, trusted, p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestDefaultPolicyConstants(t *testing.T) {
	policy := service.ReleasePolicy()
	if policy.Issuer != "https://token.actions.githubusercontent.com" {
		t.Errorf("issuer = %q", policy.Issuer)
	}
	if policy.SAN != "https://github.com/arcorbis/action-runner-scaler/.github/workflows/release.yml@refs/heads/main" {
		t.Errorf("SAN = %q", policy.SAN)
	}
	if policy.PredicateType != "https://slsa.dev/provenance/v1" {
		t.Errorf("predicate type = %q", policy.PredicateType)
	}
}
