package credentials_test

import (
	"encoding/pem"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/credentials"
	"github.com/arcorbis/action-runner-scaler/internal/credentials/credentialstest"
)

func keyFile(t *testing.T, content string, mode fs.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// refusedKeyFile fails unless the error names path, holds want and holds none of the secrets.
func refusedKeyFile(t *testing.T, path, want string, secrets ...string) {
	t.Helper()
	key, err := credentials.ReadKeyFile(path)
	if err == nil {
		t.Fatalf("ReadKeyFile accepted %s, want an error with %q", path, want)
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to name %s and say %q", err, path, want)
	}
	for _, text := range secrets {
		if text != "" && strings.Contains(err.Error(), text) {
			t.Fatalf("error %q holds the content", err)
		}
	}
	if key.Reveal() != "" {
		t.Fatal("a refused file returned a key")
	}
}

func TestReadKeyFileReturnsThePEM(t *testing.T) {
	for name, want := range map[string]string{"pkcs8": testPEM(t), "pkcs1": testRSAPEM(t)} {
		for _, mode := range []fs.FileMode{0o400, 0o600} {
			t.Run(name+"/"+mode.String(), func(t *testing.T) {
				key, err := credentials.ReadKeyFile(keyFile(t, want, mode))
				if err != nil {
					t.Fatal(err)
				}
				if key.Reveal() != want {
					t.Fatalf("Reveal = %q, want the PEM", key.Reveal())
				}
			})
		}
	}
}

func TestReadKeyFileRefusesAFileOpenToGroupOrOthers(t *testing.T) {
	pemText := testPEM(t)
	body := strings.Split(strings.TrimSpace(pemText), "\n")[1]
	for _, mode := range []fs.FileMode{0o640, 0o604, 0o644, 0o660, 0o606, 0o601, 0o610, 0o620, 0o602, 0o666} {
		t.Run(mode.String(), func(t *testing.T) {
			path := keyFile(t, pemText, mode)
			refusedKeyFile(t, path, "mode 0"+modeText(mode), body, "BEGIN")
		})
	}
}

func modeText(mode fs.FileMode) string {
	const digits = "01234567"
	value := uint32(mode.Perm())
	return string([]byte{digits[value>>6&7], digits[value>>3&7], digits[value&7]})
}

func TestReadKeyFileRefusesWhatIsNotAPEMPrivateKey(t *testing.T) {
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("invented-certificate-bytes")}))
	cases := map[string]string{
		"empty":       "",
		"plain text":  "invented-plain-secret\n",
		"certificate": certificate,
		"truncated":   strings.Split(testPEM(t), "\n")[0] + "\ninvented-truncated-body\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := keyFile(t, content, 0o600)
			refusedKeyFile(t, path, "not a PEM private key", "invented-plain-secret", "invented-truncated-body", "BEGIN")
		})
	}
}

func TestReadKeyFileBoundsTheSize(t *testing.T) {
	pemText := testPEM(t)
	atBound := pemText + strings.Repeat("\n", credentials.MaxKeyBytes-len(pemText))
	if _, err := credentials.ReadKeyFile(keyFile(t, atBound, 0o600)); err != nil {
		t.Fatalf("a file of %d bytes: %v", credentials.MaxKeyBytes, err)
	}
	path := keyFile(t, atBound+"\n", 0o600)
	refusedKeyFile(t, path, "larger than", "BEGIN")
}

func TestReadKeyFileRefusesARelativePath(t *testing.T) {
	path := keyFile(t, testPEM(t), 0o600)
	relative, err := filepath.Rel(mustGetwd(t), path)
	if err != nil {
		t.Fatal(err)
	}
	refusedKeyFile(t, relative, "not absolute")
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestReadKeyFileRefusesAFileThatIsNotRegular(t *testing.T) {
	refusedKeyFile(t, t.TempDir(), "not a regular file")
}

func TestReadKeyFileReportsAMissingFile(t *testing.T) {
	refusedKeyFile(t, filepath.Join(t.TempDir(), "absent.pem"), "no such file")
}

func TestFetchBoundsTheValueLikeTheFile(t *testing.T) {
	pemText := testPEM(t)
	value := pemText + strings.Repeat("\n", credentials.MaxKeyBytes-len(pemText)+1)
	bws := credentialstest.Install(t, credentialstest.Script{Stdout: output(t, value)})
	_, err := fetch(t, bws)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("error = %v, want one about the size", err)
	}
}
