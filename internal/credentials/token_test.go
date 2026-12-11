package credentials_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/credentials"
)

const secret = "0.invented-token.value"

func tokenFile(t *testing.T, content string, fileMode, directoryMode fs.FileMode) string {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "token")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, fileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, directoryMode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })
	return path
}

func refused(t *testing.T, path, reason string) {
	t.Helper()
	token, err := credentials.LoadToken(path)
	if err == nil {
		t.Fatalf("Load accepted the file, want an error about %q", reason)
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), reason) {
		t.Fatalf("error = %q, want it to name %s and say %q", err, path, reason)
	}
	if strings.Contains(err.Error(), "invented") {
		t.Fatalf("error %q quotes the token", err)
	}
	if token.Reveal() != "" {
		t.Fatal("a refused file still returned a token")
	}
}

func TestLoadReadsAPrivateFileWithoutItsLineEnd(t *testing.T) {
	for _, mode := range []fs.FileMode{0o400, 0o600} {
		token, err := credentials.LoadToken(tokenFile(t, secret+"\n", mode, 0o700))
		if err != nil {
			t.Fatalf("mode %o: %v", mode, err)
		}
		if token.Reveal() != secret {
			t.Fatalf("mode %o: token differs from the file content", mode)
		}
	}
}

func TestLoadNamesAMissingFile(t *testing.T) {
	path := filepath.Join(filepath.Dir(tokenFile(t, secret, 0o400, 0o700)), "absent")
	_, err := credentials.LoadToken(path)
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), path) {
		t.Fatalf("error = %v, want a missing-file error naming %s", err, path)
	}
}

func TestLoadRefusesAFileOthersCanOpen(t *testing.T) {
	for _, mode := range []fs.FileMode{0o440, 0o404, 0o420, 0o402, 0o410, 0o401} {
		refused(t, tokenFile(t, secret, mode, 0o700), "group or others")
	}
}

func TestLoadRefusesADirectoryOthersCanOpen(t *testing.T) {
	for _, mode := range []fs.FileMode{0o750, 0o705, 0o720, 0o701} {
		refused(t, tokenFile(t, secret, 0o400, mode), "directory")
	}
}

func TestLoadRefusesASymbolicLink(t *testing.T) {
	target := tokenFile(t, secret, 0o400, 0o700)
	link := filepath.Join(filepath.Dir(target), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	refused(t, link, "regular file")
}

func TestLoadRefusesADirectoryInPlaceOfTheFile(t *testing.T) {
	path := filepath.Join(filepath.Dir(tokenFile(t, secret, 0o400, 0o700)), "folder")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	refused(t, path, "regular file")
}

func TestLoadRefusesAFileOfAnotherUser(t *testing.T) {
	path := tokenFile(t, secret, 0o400, 0o700)
	_, err := credentials.LoadTokenOwnedBy(path, os.Getuid()+1)
	if err == nil || !strings.Contains(err.Error(), "owned") || !strings.Contains(err.Error(), path) {
		t.Fatalf("error = %v, want one about the owner naming %s", err, path)
	}
}

func TestLoadRefusesAnEmptyToken(t *testing.T) {
	for _, content := range []string{"", "\n", "  \n"} {
		refused(t, tokenFile(t, content, 0o400, 0o700), "empty")
	}
}

func TestLoadRefusesContentThatIsNotOneToken(t *testing.T) {
	for _, content := range []string{secret + "\nsecond", "invented token"} {
		refused(t, tokenFile(t, content, 0o400, 0o700), "one line")
	}
}

func TestLoadRefusesAnOversizedFile(t *testing.T) {
	refused(t, tokenFile(t, strings.Repeat("i", 4097), 0o400, 0o700), "larger")
	if _, err := credentials.LoadToken(tokenFile(t, strings.Repeat("i", 4096), 0o400, 0o700)); err != nil {
		t.Fatalf("a file at the limit: %v", err)
	}
}

func TestATokenNeverPrintsItself(t *testing.T) {
	token, err := credentials.LoadToken(tokenFile(t, secret, 0o400, 0o700))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(struct{ Token credentials.Token }{token})
	if err != nil {
		t.Fatal(err)
	}
	printed := []string{
		fmt.Sprint(token), fmt.Sprintf("%s", token), fmt.Sprintf("%q", token), fmt.Sprintf("%+v", token),
		fmt.Sprintf("%#v", token), fmt.Sprintf("%x", token), fmt.Sprintf("%d", token),
		fmt.Sprintf("%v", struct{ token credentials.Token }{token}), fmt.Sprintf("%+v", &token), string(encoded),
	}
	for _, text := range printed {
		if strings.Contains(text, "invented") || strings.Contains(text, fmt.Sprintf("%x", "invented")) {
			t.Fatalf("printed token: %s", text)
		}
	}
}
