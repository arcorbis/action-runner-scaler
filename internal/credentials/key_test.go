package credentials_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/credentials"
)

func testPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func testRSAPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func TestAKeyNeverPrintsItself(t *testing.T) {
	pemText := testPEM(t)
	key, err := credentials.ReadKeyFile(keyFile(t, pemText, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(struct{ Key credentials.Key }{key})
	if err != nil {
		t.Fatal(err)
	}
	alone, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	if string(alone) != `"[redacted]"` {
		t.Fatalf("JSON = %s", alone)
	}
	printed := []string{
		fmt.Sprint(key), fmt.Sprintf("%s", key), fmt.Sprintf("%q", key), fmt.Sprintf("%+v", key),
		fmt.Sprintf("%#v", key), fmt.Sprintf("%x", key), fmt.Sprintf("%d", key), fmt.Sprintf("%v", &key),
		fmt.Sprintf("%+v", struct{ Key credentials.Key }{key}), string(encoded),
	}
	body := strings.Split(strings.TrimSpace(pemText), "\n")[1]
	for _, text := range printed {
		if strings.Contains(text, body) || strings.Contains(text, "BEGIN") || !strings.Contains(text, "[redacted]") {
			t.Fatalf("printed key: %s", text)
		}
	}
}

func TestAKeyInAnUnexportedFieldLeaksNoText(t *testing.T) {
	key, err := credentials.ReadKeyFile(keyFile(t, testPEM(t), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf("%v %+v", struct{ key credentials.Key }{key}, struct{ key credentials.Key }{key})
	if strings.Contains(text, "BEGIN") || strings.Contains(text, "PRIVATE") {
		t.Fatalf("printed key: %s", text)
	}
}

func TestTheZeroKeyRevealsNothing(t *testing.T) {
	if (credentials.Key{}).Reveal() != "" {
		t.Fatal("the zero key holds a value")
	}
}
