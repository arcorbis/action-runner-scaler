package command

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/actions/scaleset"
)

// TestHTTPClientNegotiatesHybridKeyExchange checks the TLS group used by the command's HTTP client.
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
	client := newHTTPClient(scaleset.HTTPClientConfig{RootCAs: roots})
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
