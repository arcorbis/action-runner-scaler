package github_test

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/github"
)

// TestHTTPClientNegotiatesHybridKeyExchange checks the TLS group used by the HTTP client of the GitHub client.
func TestHTTPClientNegotiatesHybridKeyExchange(t *testing.T) {
	curve := make(chan tls.CurveID, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		curve <- r.TLS.CurveID
		w.WriteHeader(http.StatusNoContent)
	}))
	server.StartTLS()
	defer server.Close()

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client := github.NewHTTPClient(scaleset.HTTPClientConfig{RootCAs: roots})
	defer client.CloseIdleConnections()

	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if got, want := <-curve, tls.X25519MLKEM768; got != want {
		t.Errorf("negotiated curve = %v, want %v", got, want)
	}
}
