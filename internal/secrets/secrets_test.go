package secrets

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/bootstrap"
)

const (
	tokenValue = "invented-access-token"
	secretID   = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	// marker is in every output of the fake that an error must never carry.
	marker = "invented-output-marker"
)

func testToken(t *testing.T) bootstrap.Token {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "bootstrap")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "token")
	if err := os.WriteFile(path, []byte(tokenValue+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	token, err := bootstrap.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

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

func output(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]string{"id": secretID, "key": "invented-name", "value": value})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func fetch(t *testing.T, bws string) (Key, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return Fetch(ctx, bws, testToken(t), secretID)
}

func TestFetchReturnsThePEMOfTheSecret(t *testing.T) {
	for name, want := range map[string]string{"pkcs8": testPEM(t), "pkcs1": testRSAPEM(t)} {
		t.Run(name, func(t *testing.T) {
			bws := install(t, script{Stdout: output(t, want)})
			key, err := fetch(t, bws)
			if err != nil {
				t.Fatal(err)
			}
			if key.Reveal() != want {
				t.Fatalf("Reveal = %q, want the PEM", key.Reveal())
			}
			got := recorded(t, bws)
			if wantArguments := []string{"secret", "get", secretID, "--output", "json"}; !slices.Equal(got.Arguments, wantArguments) {
				t.Fatalf("arguments = %q, want %q", got.Arguments, wantArguments)
			}
			wantEnvironment := []string{"BWS_ACCESS_TOKEN=" + tokenValue, "HOME=" + filepath.Dir(bws)}
			slices.Sort(got.Environment)
			if !slices.Equal(got.Environment, wantEnvironment) {
				t.Fatalf("environment = %q, want %q", got.Environment, wantEnvironment)
			}
		})
	}
}

func TestFetchKeepsTheTokenOutOfTheArguments(t *testing.T) {
	bws := install(t, script{Stdout: output(t, testPEM(t))})
	if _, err := fetch(t, bws); err != nil {
		t.Fatal(err)
	}
	for _, argument := range recorded(t, bws).Arguments {
		if strings.Contains(argument, tokenValue) {
			t.Fatalf("argument %q holds the token", argument)
		}
	}
}

func TestFetchReadsHOMEWhenItIsCalled(t *testing.T) {
	bws := install(t, script{Stdout: output(t, testPEM(t))})
	other := t.TempDir()
	content, err := json.Marshal(script{Exit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, fakeScript), content, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", other)
	_, err = fetch(t, bws)
	if err == nil || !strings.Contains(err.Error(), "exited with code 5") {
		t.Fatalf("error = %v, want the exit code of the script in the new HOME", err)
	}
}

func TestFetchScrubsTheTokenOfAFailure(t *testing.T) {
	bws := install(t, script{Stdout: marker, Stderr: "denied for " + tokenMark + " twice " + tokenMark + "\nsecond line " + marker, Exit: 7})
	_, err := fetch(t, bws)
	if err == nil {
		t.Fatal("no error")
	}
	text := err.Error()
	for _, want := range []string{secretID, "exited with code 7", "denied for [redacted] twice [redacted]"} {
		if !strings.Contains(text, want) {
			t.Fatalf("error %q lacks %q", text, want)
		}
	}
	for _, never := range []string{tokenValue, marker} {
		if strings.Contains(text, never) {
			t.Fatalf("error %q holds %q", text, never)
		}
	}
}

func TestFetchCutsTheFirstLineOfStandardError(t *testing.T) {
	bws := install(t, script{Stderr: strings.Repeat("q", 300) + "\n", Exit: 1})
	_, err := fetch(t, bws)
	if err == nil {
		t.Fatal("no error")
	}
	if got := strings.Count(err.Error(), "q"); got != 200 {
		t.Fatalf("error holds %d q characters, want 200 of the line: %v", got, err)
	}
	bws = install(t, script{Stderr: strings.Repeat("q", 200) + "!", Exit: 1})
	_, err = fetch(t, bws)
	if err == nil || strings.Contains(err.Error(), "!") {
		t.Fatalf("error = %v, want the line cut at 200 bytes", err)
	}
}

func TestFetchScrubsATokenAtTheCut(t *testing.T) {
	line := strings.Repeat("q", 195) + tokenMark
	bws := install(t, script{Stderr: line, Exit: 1})
	_, err := fetch(t, bws)
	if err == nil || strings.Contains(err.Error(), tokenValue[:5]) {
		t.Fatalf("error = %v, want no part of the token", err)
	}
}

func TestFetchNamesTheSecretWhenTheFailureHasNoOutput(t *testing.T) {
	bws := install(t, script{Exit: 3})
	_, err := fetch(t, bws)
	if err == nil || !strings.Contains(err.Error(), secretID) || !strings.Contains(err.Error(), "exited with code 3") {
		t.Fatalf("error = %v, want the secret id and the exit code", err)
	}
}

func TestFetchRefusesAnOutputThatIsNotAKey(t *testing.T) {
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("invented")}))
	cases := map[string]string{
		"invalid JSON":          "not json " + marker,
		"missing value":         `{"id":"` + secretID + `","note":"` + marker + `"}`,
		"empty value":           output(t, ""),
		"value not PEM":         output(t, marker),
		"value is a cert":       output(t, certificate+marker),
		"value is not a string": `{"value":["` + marker + `"]}`,
	}
	for name, stdout := range cases {
		t.Run(name, func(t *testing.T) {
			bws := install(t, script{Stdout: stdout})
			key, err := fetch(t, bws)
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), secretID) {
				t.Fatalf("error %q does not name the secret", err)
			}
			if strings.Contains(err.Error(), marker) {
				t.Fatalf("error %q holds the output", err)
			}
			if key.Reveal() != "" {
				t.Fatal("a key came with the error")
			}
		})
	}
}

func TestFetchRefusesBeforeRunning(t *testing.T) {
	token := testToken(t)
	bws := install(t, script{Stdout: output(t, testPEM(t))})
	relative, err := filepath.Rel(t.TempDir(), bws)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct{ path, id, want string }{
		"relative path":    {relative, secretID, "absolute"},
		"bare name":        {fakeName, secretID, "absolute"},
		"empty path":       {"", secretID, "absolute"},
		"empty id":         {bws, "", "UUID"},
		"not a UUID":       {bws, "invented", "UUID"},
		"UUID with suffix": {bws, secretID + "0", "UUID"},
		"option shaped id": {bws, "--" + secretID[2:], "UUID"},
		"braced UUID":      {bws, "{" + secretID + "}", "UUID"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Fetch(context.Background(), c.path, token, c.id)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want one with %q", err, c.want)
			}
			if _, statErr := os.Stat(filepath.Join(filepath.Dir(bws), fakeRecord)); statErr == nil {
				t.Fatal("bws ran")
			}
		})
	}
}

func TestFetchAcceptsAnUpperCaseUUID(t *testing.T) {
	bws := install(t, script{Stdout: output(t, testPEM(t))})
	if _, err := Fetch(context.Background(), bws, testToken(t), strings.ToUpper(secretID)); err != nil {
		t.Fatal(err)
	}
}

func TestFetchStopsWithItsContext(t *testing.T) {
	bws := install(t, script{Stdout: output(t, testPEM(t))})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Fetch(ctx, bws, testToken(t), secretID); err == nil || !strings.Contains(err.Error(), secretID) {
		t.Fatalf("error = %v, want one naming the secret", err)
	}
}

func TestFetchReportsAMissingBinary(t *testing.T) {
	_, err := Fetch(context.Background(), filepath.Join(t.TempDir(), "absent"), testToken(t), secretID)
	if err == nil || !strings.Contains(err.Error(), secretID) {
		t.Fatalf("error = %v, want one naming the secret", err)
	}
}

func TestAKeyNeverPrintsItself(t *testing.T) {
	pemText := testPEM(t)
	key, err := fetch(t, install(t, script{Stdout: output(t, pemText)}))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(struct{ Key Key }{key})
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
		fmt.Sprintf("%+v", struct{ Key Key }{key}), string(encoded),
	}
	body := strings.Split(strings.TrimSpace(pemText), "\n")[1]
	for _, text := range printed {
		if strings.Contains(text, body) || strings.Contains(text, "BEGIN") || !strings.Contains(text, "[redacted]") {
			t.Fatalf("printed key: %s", text)
		}
	}
}

func TestAKeyInAnUnexportedFieldLeaksNoText(t *testing.T) {
	key, err := fetch(t, install(t, script{Stdout: output(t, testPEM(t))}))
	if err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf("%v %+v", struct{ key Key }{key}, struct{ key Key }{key})
	if strings.Contains(text, "BEGIN") || strings.Contains(text, "PRIVATE") {
		t.Fatalf("printed key: %s", text)
	}
}

func TestTheZeroKeyRevealsNothing(t *testing.T) {
	if (Key{}).Reveal() != "" {
		t.Fatal("the zero key holds a value")
	}
}

func TestValidateID(t *testing.T) {
	for _, id := range []string{secretID, strings.ToUpper(secretID)} {
		if err := ValidateID(id); err != nil {
			t.Fatalf("ValidateID(%q) = %v", id, err)
		}
	}
	for _, id := range []string{"", "invented", secretID + "0", "--" + secretID[2:], "{" + secretID + "}"} {
		if err := ValidateID(id); err == nil || !strings.Contains(err.Error(), "UUID") {
			t.Fatalf("ValidateID(%q) = %v, want an error naming UUID", id, err)
		}
	}
}
