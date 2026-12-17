package credentials_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/logging"
	"github.com/arcorbis/action-runner-scaler/internal/logging/loggingtest"
)

const jwtClientID = "Iv1.invented"

func newRSAKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func rewrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newProvider(t *testing.T, path string) (*credentials.FileJWTProvider, *loggingtest.Recorder) {
	t.Helper()
	recorder := loggingtest.New()
	return credentials.NewFileJWTProvider(jwtClientID, path, credentials.ReadKeyFile, recorder.Logger()), recorder
}

// verifies reports whether token is signed by key.
func verifies(token string, key *rsa.PrivateKey) bool {
	_, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithLeeway(time.Hour))
	return err == nil
}

func TestFileJWTProviderReadsTheFileAtEachToken(t *testing.T) {
	oldKey, oldPEM := newRSAKey(t)
	newKey, newPEM := newRSAKey(t)
	path := keyFile(t, oldPEM, 0o600)
	provider, _ := newProvider(t, path)
	first, err := provider.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !verifies(first, oldKey) {
		t.Fatal("the first token does not verify with the first key")
	}
	rewrite(t, path, newPEM)
	second, err := provider.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !verifies(second, newKey) {
		t.Error("the second token does not verify with the new key")
	}
	if verifies(second, oldKey) {
		t.Error("the second token verifies with the old key")
	}
}

func TestFileJWTProviderKeepsTheLastGoodKeyWithOneWarningPerStreak(t *testing.T) {
	key, keyPEM := newRSAKey(t)
	path := keyFile(t, keyPEM, 0o600)
	provider, recorder := newProvider(t, path)
	if _, err := provider.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	broken := map[string]func(){
		"invalid": func() { rewrite(t, path, "not a key, SECRETWORD") },
		"missing": func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, breakFile := range broken {
		t.Run(name, func(t *testing.T) {
			before := len(recorder.Events(logging.EventKeyFileReadFailed))
			breakFile()
			for range 2 {
				token, err := provider.Token(context.Background())
				if err != nil {
					t.Fatalf("Token = %v, want the last good key", err)
				}
				if !verifies(token, key) {
					t.Fatal("the token is not signed by the last good key")
				}
			}
			if got := len(recorder.Events(logging.EventKeyFileReadFailed)) - before; got != 1 {
				t.Fatalf("%d warnings across two failures, want 1", got)
			}
			// A good read ends the streak: the next failure warns again.
			rewrite(t, path, keyPEM)
			if _, err := provider.Token(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
	if got := len(recorder.Events(logging.EventKeyFileReadFailed)); got != 2 {
		t.Errorf("%d warnings over two streaks, want 2", got)
	}
	for _, record := range recorder.Events(logging.EventKeyFileReadFailed) {
		record.Check(t, "SECRETWORD", "BEGIN RSA", keyPEM[40:80])
	}
	if log := recorder.String(); strings.Contains(log, "SECRETWORD") || strings.Contains(log, keyPEM[40:80]) {
		t.Errorf("the log holds key text: %s", log)
	}
}

func TestFileJWTProviderFailsWhenTheFirstReadFails(t *testing.T) {
	path := keyFile(t, "not a key, SECRETWORD", 0o600)
	provider, recorder := newProvider(t, path)
	token, err := provider.Token(context.Background())
	if err == nil || token != "" {
		t.Fatalf("Token = %q, %v, want an error", token, err)
	}
	if strings.Contains(err.Error(), "SECRETWORD") {
		t.Errorf("the error holds the file content: %v", err)
	}
	if got := len(recorder.Events(logging.EventKeyFileReadFailed)); got != 0 {
		t.Errorf("%d warnings before a good read, want 0", got)
	}
}

func TestFileJWTProviderRefusesAFileOpenToOthers(t *testing.T) {
	_, keyPEM := newRSAKey(t)
	path := keyFile(t, keyPEM, 0o644)
	provider, _ := newProvider(t, path)
	if _, err := provider.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "must give nothing to group or others") {
		t.Fatalf("Token = %v, want a refusal of the mode", err)
	}
}

func TestFileJWTProviderFailsWhenTheFirstParseFails(t *testing.T) {
	// A PEM private key that is not an RSA key passes the file check and fails the parse.
	path := keyFile(t, testPEM(t), 0o600)
	provider, _ := newProvider(t, path)
	if _, err := provider.Token(context.Background()); err == nil {
		t.Fatal("Token accepted a key that is not RSA")
	}
}

func TestFileJWTProviderClaims(t *testing.T) {
	key, keyPEM := newRSAKey(t)
	provider, _ := newProvider(t, keyFile(t, keyPEM, 0o600))
	token, err := provider.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	claims := jwt.RegisteredClaims{}
	if _, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"})); err != nil {
		t.Fatal(err)
	}
	if claims.Issuer != jwtClientID {
		t.Errorf("iss = %q, want the client ID", claims.Issuer)
	}
	if lifetime := claims.ExpiresAt.Sub(claims.IssuedAt.Time); lifetime <= 0 || lifetime > 10*time.Minute {
		t.Errorf("exp - iat = %v, want at most 10 minutes", lifetime)
	}
}

func TestFileJWTProviderFallsBackToTheLatestGoodKey(t *testing.T) {
	oldKey, oldPEM := newRSAKey(t)
	newKey, newPEM := newRSAKey(t)
	path := keyFile(t, oldPEM, 0o600)
	provider, _ := newProvider(t, path)
	if _, err := provider.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	rewrite(t, path, newPEM)
	if _, err := provider.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	rewrite(t, path, "not a key")
	token, err := provider.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !verifies(token, newKey) || verifies(token, oldKey) {
		t.Error("the fallback token is not signed by the latest good key")
	}
}
