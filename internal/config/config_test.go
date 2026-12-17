package config_test

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/config"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

const validFile = `{
  "organization_url": "https://github.com/example-org",
  "runner_group": "default",
  "host": "lab-1",
  "architecture": "ARM64",
  "image": "registry.example.test/example-org/runner:1.2.3@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "classes": {"small": 4, "large": 1},
  "github_app": {"client_id": "Iv1.0123456789abcdef", "installation_id": 4242},
  "bitwarden": {"secret_id": "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", "bws_path": "/opt/example/bin/bws"},
  "bootstrap_token_path": "/etc/example/bootstrap-token",
  "podman": {
    "path": "/opt/example/bin/podman",
    "environment": ["PATH=/usr/bin:/bin", "HOME=/home/runner"],
    "machine": "example-machine",
    "machine_idle_delay": "10m"
  },
  "runner_idle_delay": "30s",
  "macos": {
    "max_runners": 1,
    "tart_path": "/opt/example/bin/tart",
    "ssh_path": "/usr/bin/ssh",
    "ssh_key_path": "/etc/example/runner-key",
    "image": "example-runner-macos-1.0",
    "guest_user": "runner",
    "boot_timeout": "2m"
  },
  "log_level": "WARN",
  "metrics": {"listen": "127.0.0.1:9464"}
}`

// document returns the valid file as a generic tree.
func document(t *testing.T) map[string]any {
	t.Helper()
	var tree map[string]any
	if err := json.Unmarshal([]byte(validFile), &tree); err != nil {
		t.Fatalf("decode the valid file: %v", err)
	}
	return tree
}

// at returns the object holding the last element of the dotted path.
func at(t *testing.T, tree map[string]any, path string) (map[string]any, string) {
	t.Helper()
	parts := strings.Split(path, ".")
	for _, part := range parts[:len(parts)-1] {
		next, ok := tree[part].(map[string]any)
		if !ok {
			t.Fatalf("path %q: %q is not an object", path, part)
		}
		tree = next
	}
	return tree, parts[len(parts)-1]
}

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func encode(t *testing.T, tree map[string]any) string {
	t.Helper()
	content, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func loadString(t *testing.T, content string) (config.Config, error) {
	t.Helper()
	return config.Load(write(t, content))
}

func TestLoadReadsEveryField(t *testing.T) {
	got, err := loadString(t, validFile)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := config.Config{
		OrganizationURL:    "https://github.com/example-org",
		RunnerGroup:        "default",
		Host:               "lab-1",
		Architecture:       runner.ARM64,
		Image:              "registry.example.test/example-org/runner:1.2.3@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Classes:            map[runner.ClassName]int{"small": 4, "large": 1},
		GitHubApp:          config.GitHubApp{ClientID: "Iv1.0123456789abcdef", InstallationID: 4242},
		Bitwarden:          &config.Bitwarden{SecretID: "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", BwsPath: "/opt/example/bin/bws"},
		BootstrapTokenPath: "/etc/example/bootstrap-token",
		Podman: config.Podman{
			Path:             "/opt/example/bin/podman",
			Environment:      []string{"PATH=/usr/bin:/bin", "HOME=/home/runner"},
			Machine:          "example-machine",
			MachineIdleDelay: 10 * time.Minute,
		},
		RunnerIdleDelay: 30 * time.Second,
		MacOS: &config.MacOS{
			MaxRunners:  1,
			TartPath:    "/opt/example/bin/tart",
			SSHPath:     "/usr/bin/ssh",
			SSHKeyPath:  "/etc/example/runner-key",
			Image:       "example-runner-macos-1.0",
			GuestUser:   "runner",
			BootTimeout: 2 * time.Minute,
		},
		LogLevel: slog.LevelWarn,
		Metrics:  &config.Metrics{Listen: "127.0.0.1:9464"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
}

func TestLoadAcceptsTheX64Architecture(t *testing.T) {
	tree := document(t)
	tree["architecture"] = "X64"
	got, err := loadString(t, encode(t, tree))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Architecture != runner.X64 {
		t.Fatalf("Architecture = %q, want X64", got.Architecture)
	}
}

func TestLoadWithoutMachineLeavesItEmpty(t *testing.T) {
	tree := document(t)
	podman := tree["podman"].(map[string]any)
	delete(podman, "machine")
	delete(podman, "machine_idle_delay")
	got, err := loadString(t, encode(t, tree))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Podman.Machine != "" || got.Podman.MachineIdleDelay != 0 {
		t.Fatalf("Podman machine = %q, %v, want none", got.Podman.Machine, got.Podman.MachineIdleDelay)
	}
}

func TestLoadWithoutMacOSHasNoMacOSBackend(t *testing.T) {
	tree := document(t)
	delete(tree, "macos")
	got, err := loadString(t, encode(t, tree))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.MacOS != nil {
		t.Fatalf("MacOS = %+v, want none", got.MacOS)
	}
}

func TestLoadWithoutMetricsServesNoMetrics(t *testing.T) {
	tree := document(t)
	delete(tree, "metrics")
	got, err := loadString(t, encode(t, tree))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Metrics != nil {
		t.Fatalf("Metrics = %+v, want none", got.Metrics)
	}
}

func TestLoadWithoutALogLevelLogsFromInfo(t *testing.T) {
	tree := document(t)
	delete(tree, "log_level")
	got, err := loadString(t, encode(t, tree))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.LogLevel != slog.LevelInfo {
		t.Fatalf("LogLevel = %s, want INFO", got.LogLevel)
	}
}

func TestLoadReadsEachLogLevel(t *testing.T) {
	for text, want := range map[string]slog.Level{"DEBUG": slog.LevelDebug, "INFO": slog.LevelInfo, "WARN": slog.LevelWarn, "ERROR": slog.LevelError} {
		tree := document(t)
		tree["log_level"] = text
		got, err := loadString(t, encode(t, tree))
		if err != nil {
			t.Fatalf("Load with log_level %s: %v", text, err)
		}
		if got.LogLevel != want {
			t.Errorf("LogLevel of %s = %s, want %s", text, got.LogLevel, want)
		}
	}
}

func TestLoadAcceptsEachListenAddress(t *testing.T) {
	for _, address := range []string{"127.0.0.1:1", "0.0.0.0:65535", "[::1]:9464", "localhost:9464"} {
		tree := document(t)
		tree["metrics"] = map[string]any{"listen": address}
		got, err := loadString(t, encode(t, tree))
		if err != nil {
			t.Errorf("Load with metrics.listen %s: %v", address, err)
			continue
		}
		if got.Metrics == nil || got.Metrics.Listen != address {
			t.Errorf("Metrics = %+v, want the address %s", got.Metrics, address)
		}
	}
}

func TestLoadRefusesABadListenAddressWithoutWritingIt(t *testing.T) {
	cases := map[string]any{
		"no port":          "127.0.0.1",
		"empty port":       "127.0.0.1:",
		"port zero":        "127.0.0.1:0",
		"port too high":    "127.0.0.1:65536",
		"negative port":    "127.0.0.1:-1",
		"named port":       "127.0.0.1:http",
		"signed port":      "127.0.0.1:+9464",
		"no host":          ":9464",
		"empty":            "",
		"two colons":       "127.0.0.1:94:64",
		"not a string":     9464,
		"missing":          nil,
		"a path":           "/run/metrics.sock",
		"unbracketed IPv6": "::1:9464",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			tree := document(t)
			metrics := map[string]any{}
			if value != nil {
				metrics["listen"] = value
			}
			tree["metrics"] = metrics
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), "listen") {
				t.Fatalf("Load error = %v, want one naming metrics.listen", err)
			}
			// The file path comes first and may hold any digit.
			_, detail, _ := strings.Cut(err.Error(), "config.json")
			if text, ok := value.(string); ok && text != "" {
				for _, part := range strings.Split(text, ":") {
					if len(part) > 1 && strings.Contains(detail, part) {
						t.Errorf("Load error %q holds %q of the address", err, part)
					}
				}
			}
		})
	}
}

func TestLoadRefusesAnUnknownLogLevel(t *testing.T) {
	for _, value := range []any{"debug", "TRACE", "INFO+2", "FATAL", "", 4} {
		tree := document(t)
		tree["log_level"] = value
		if _, err := loadString(t, encode(t, tree)); err == nil || !strings.Contains(err.Error(), "log_level") {
			t.Errorf("Load error with log_level %v = %v, want one naming log_level", value, err)
		}
	}
}

func TestLoadAcceptsTheBoundsOfTheMacOSBackend(t *testing.T) {
	for _, c := range []struct {
		field string
		value any
	}{
		{"max_runners", 2}, {"boot_timeout", "30s"}, {"boot_timeout", "10m"},
		{"guest_user", "a" + strings.Repeat("b", 31)}, {"guest_user", "ci_runner-2"}, {"image", "Runner_Image.v2-1"},
	} {
		tree := document(t)
		tree["macos"].(map[string]any)[c.field] = c.value
		if _, err := loadString(t, encode(t, tree)); err != nil {
			t.Errorf("Load with macos.%s %v: %v", c.field, c.value, err)
		}
	}
}

func TestLoadRefusesUnknownFields(t *testing.T) {
	for _, path := range []string{"extra", "github_app.extra", "bitwarden.extra", "podman.extra", "macos.extra", "metrics.extra"} {
		t.Run(path, func(t *testing.T) {
			tree := document(t)
			object, key := at(t, tree, path)
			object[key] = "value"
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), "extra") {
				t.Fatalf("Load error = %v, want one naming the unknown field", err)
			}
		})
	}
}

func TestLoadRefusesAMissingRequiredField(t *testing.T) {
	paths := []string{
		"organization_url", "runner_group", "host", "architecture", "image", "classes",
		"github_app", "github_app.client_id", "github_app.installation_id",
		"bitwarden", "bitwarden.secret_id", "bitwarden.bws_path",
		"bootstrap_token_path", "podman", "podman.path", "podman.environment",
		"runner_idle_delay", "macos.max_runners", "macos.tart_path", "macos.ssh_path", "macos.ssh_key_path",
		"macos.image", "macos.guest_user", "macos.boot_timeout",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			tree := document(t)
			object, key := at(t, tree, path)
			delete(object, key)
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("Load error = %v, want one naming %q", err, key)
			}
		})
	}
}

func TestLoadRefusesAnEmptyRequiredField(t *testing.T) {
	paths := []string{
		"organization_url", "runner_group", "host", "architecture", "image",
		"github_app.client_id", "bitwarden.secret_id", "bitwarden.bws_path",
		"bootstrap_token_path", "podman.path", "runner_idle_delay", "macos.tart_path", "macos.ssh_path",
		"macos.ssh_key_path", "macos.image", "macos.guest_user", "macos.boot_timeout",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			tree := document(t)
			object, key := at(t, tree, path)
			object[key] = ""
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("Load error = %v, want one naming %q", err, key)
			}
		})
	}
}

func TestLoadRefusesAnInvalidValue(t *testing.T) {
	cases := []struct {
		name  string
		path  string
		value any
		want  string
	}{
		{"relative bws path", "bitwarden.bws_path", "bin/bws", "bws_path"},
		{"relative token path", "bootstrap_token_path", "token", "bootstrap_token_path"},
		{"relative podman path", "podman.path", "podman", "podman.path"},
		{"unknown architecture", "architecture", "ARM", "architecture"},
		{"lower case architecture", "architecture", "arm64", "architecture"},
		{"bad runner delay", "runner_idle_delay", "soon", "runner_idle_delay"},
		{"runner delay without unit", "runner_idle_delay", "30", "runner_idle_delay"},
		{"zero runner delay", "runner_idle_delay", "0s", "runner_idle_delay"},
		{"negative runner delay", "runner_idle_delay", "-1m", "runner_idle_delay"},
		{"runner delay as number", "runner_idle_delay", 30, "runner_idle_delay"},
		{"bad machine delay", "podman.machine_idle_delay", "later", "machine_idle_delay"},
		{"zero machine delay", "podman.machine_idle_delay", "0s", "machine_idle_delay"},
		{"zero maximum", "classes", map[string]any{"small": 0}, "small"},
		{"negative maximum", "classes", map[string]any{"small": -1}, "small"},
		{"unknown class", "classes", map[string]any{"huge": 1}, "huge"},
		{"macos among the container classes", "classes", map[string]any{"small": 1, "macos": 1}, "macos"},
		{"no class", "classes", map[string]any{}, "classes"},
		{"upper case host", "host", "Lab-1", "host"},
		{"host with a dot", "host", "lab.1", "host"},
		{"host too long for a name", "host", strings.Repeat("a", 60), "host"},
		{"secret id not a UUID", "bitwarden.secret_id", "invented", "secret_id"},
		{"zero installation id", "github_app.installation_id", 0, "installation_id"},
		{"negative installation id", "github_app.installation_id", -3, "installation_id"},
		{"empty environment", "podman.environment", []any{}, "environment"},
		{"environment entry without a name", "podman.environment", []any{"=value"}, "environment"},
		{"environment entry without equal sign", "podman.environment", []any{"PATH"}, "environment"},
		{"runner group not a string", "runner_group", 3, "runner_group"},
		{"three macOS runners", "macos.max_runners", 3, "max_runners"},
		{"zero macOS runners", "macos.max_runners", 0, "max_runners"},
		{"relative tart path", "macos.tart_path", "bin/tart", "tart_path"},
		{"relative ssh path", "macos.ssh_path", "ssh", "ssh_path"},
		{"relative ssh key path", "macos.ssh_key_path", "keys/runner", "ssh_key_path"},
		{"vm image with a slash", "macos.image", "ghcr.io/example/macos", "macos.image"},
		{"vm image with a space", "macos.image", "runner image", "macos.image"},
		{"guest user with a capital", "macos.guest_user", "Runner", "guest_user"},
		{"guest user starting with a digit", "macos.guest_user", "1runner", "guest_user"},
		{"guest user too long", "macos.guest_user", "a" + strings.Repeat("b", 32), "guest_user"},
		{"guest user with a dot", "macos.guest_user", "run.ner", "guest_user"},
		{"zero boot timeout", "macos.boot_timeout", "0s", "boot_timeout"},
		{"boot timeout below 30 seconds", "macos.boot_timeout", "29s", "boot_timeout"},
		{"boot timeout above 10 minutes", "macos.boot_timeout", "10m1s", "boot_timeout"},
		{"boot timeout with a fraction", "macos.boot_timeout", "45500ms", "boot_timeout"},
		{"macos not an object", "macos", "yes", "macos"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := document(t)
			object, key := at(t, tree, c.path)
			object[key] = c.value
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Load error = %v, want one naming %q", err, c.want)
			}
		})
	}
}

func TestLoadChecksTheHostAgainstEveryClass(t *testing.T) {
	// 49 characters fit `<host>-small-<8 hex>`; 50 do not.
	tree := document(t)
	tree["classes"] = map[string]any{"small": 1}
	tree["host"] = strings.Repeat("a", 49)
	if _, err := loadString(t, encode(t, tree)); err != nil {
		t.Fatalf("Load with a host of 49 characters: %v", err)
	}
	tree["host"] = strings.Repeat("a", 50)
	if _, err := loadString(t, encode(t, tree)); err == nil {
		t.Fatal("Load accepted a host that makes a runner name too long")
	}
}

func TestLoadRefusesAnInvalidOrganizationURL(t *testing.T) {
	cases := map[string]string{
		"http":             "http://github.com/example-org",
		"other host":       "https://example.test/example-org",
		"no organization":  "https://github.com",
		"trailing slash":   "https://github.com/example-org/",
		"repository path":  "https://github.com/example-org/repo",
		"empty query":      "https://github.com/example-org?",
		"query":            "https://github.com/example-org?x=1",
		"fragment":         "https://github.com/example-org#x",
		"user info":        "https://user@github.com/example-org",
		"port":             "https://github.com:8443/example-org",
		"not a URL":        "example-org",
		"space in the org": "https://github.com/example org",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			tree := document(t)
			tree["organization_url"] = value
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), "organization_url") {
				t.Fatalf("Load error = %v, want one naming organization_url", err)
			}
		})
	}
}

func TestLoadRefusesAnImageNotPinnedByTagAndDigest(t *testing.T) {
	const base = "registry.example.test/example-org/runner"
	const hex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cases := map[string]string{
		"no tag":               base,
		"tag without digest":   base + ":1.2.3",
		"latest":               base + ":latest",
		"latest with digest":   base + ":latest@sha256:" + hex,
		"empty tag":            base + ":",
		"digest without tag":   base + "@sha256:" + hex,
		"digest of 63 hex":     base + ":1.2.3@sha256:" + hex[1:],
		"digest of 65 hex":     base + ":1.2.3@sha256:" + hex + "0",
		"upper-case hex":       base + ":1.2.3@sha256:" + strings.ToUpper(hex),
		"another algorithm":    base + ":1.2.3@sha512:" + hex,
		"empty digest":         base + ":1.2.3@",
		"empty hex":            base + ":1.2.3@sha256:",
		"no registry":          "runner:1.2.3@sha256:" + hex,
		"space":                base + ":1 2@sha256:" + hex,
		"port without tag":     "registry.example.test:5000/runner@sha256:" + hex,
		"trailing text":        base + ":1.2.3@sha256:" + hex + "x",
		"leading text":         " " + base + ":1.2.3@sha256:" + hex,
		"two digests":          base + ":1.2.3@sha256:" + hex + "@sha256:" + hex,
		"non-hex digit":        base + ":1.2.3@sha256:g" + hex[1:],
		"upper-case algorithm": base + ":1.2.3@SHA256:" + hex,
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			tree := document(t)
			tree["image"] = value
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), "image") {
				t.Fatalf("Load error = %v, want one naming image", err)
			}
		})
	}
}

func TestLoadAcceptsAnImageWithTagAndDigest(t *testing.T) {
	tree := document(t)
	tree["image"] = "registry.example.test/example-org/runner:1.2.3@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := loadString(t, encode(t, tree)); err != nil {
		t.Fatalf("Load: %v", err)
	}
}

func TestLoadAcceptsAnImageWithARegistryPort(t *testing.T) {
	tree := document(t)
	tree["image"] = "registry.example.test:5000/runner:v1@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := loadString(t, encode(t, tree)); err != nil {
		t.Fatalf("Load: %v", err)
	}
}

func TestLoadRefusesAMachineWithoutIdleDelay(t *testing.T) {
	tree := document(t)
	delete(tree["podman"].(map[string]any), "machine_idle_delay")
	_, err := loadString(t, encode(t, tree))
	if err == nil || !strings.Contains(err.Error(), "machine_idle_delay") {
		t.Fatalf("Load error = %v, want one naming machine_idle_delay", err)
	}
}

func TestLoadRefusesAnIdleDelayWithoutMachine(t *testing.T) {
	tree := document(t)
	delete(tree["podman"].(map[string]any), "machine")
	_, err := loadString(t, encode(t, tree))
	if err == nil || !strings.Contains(err.Error(), "machine") {
		t.Fatalf("Load error = %v, want one naming machine", err)
	}
}

func TestLoadRefusesBadFiles(t *testing.T) {
	cases := map[string]string{
		"empty":         "",
		"not JSON":      "organization_url: x",
		"array":         "[]",
		"trailing data": validFile + validFile,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := loadString(t, content); err == nil {
				t.Fatal("Load accepted the file")
			}
		})
	}
}

func TestLoadNamesTheFileItCannotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.json")
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("Load error = %v, want one naming %q", err, path)
	}
}

func TestLoadRefusesAnEmptyMachineWithAnIdleDelay(t *testing.T) {
	tree := document(t)
	tree["podman"].(map[string]any)["machine"] = ""
	_, err := loadString(t, encode(t, tree))
	if err == nil || !strings.Contains(err.Error(), "machine") {
		t.Fatalf("Load error = %v, want one naming machine", err)
	}
}

func TestREADMEExampleLoads(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	_, after, found := strings.Cut(string(readme), "```json\n")
	if !found {
		t.Fatal("README holds no json example")
	}
	example, _, found := strings.Cut(after, "```")
	if !found {
		t.Fatal("README json example is not closed")
	}
	if _, err := loadString(t, example); err != nil {
		t.Fatalf("Load of the README example: %v", err)
	}
}

// keyFileDocument is the valid file with key_file in place of bitwarden and bootstrap_token_path.
func keyFileDocument(t *testing.T) map[string]any {
	t.Helper()
	tree := document(t)
	delete(tree, "bitwarden")
	delete(tree, "bootstrap_token_path")
	tree["key_file"] = "/var/lib/example/app-key.pem"
	return tree
}

func TestLoadReadsTheKeyFileSource(t *testing.T) {
	got, err := loadString(t, encode(t, keyFileDocument(t)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.KeyFile != "/var/lib/example/app-key.pem" {
		t.Errorf("KeyFile = %q, want the path of the file", got.KeyFile)
	}
	if got.Bitwarden != nil || got.BootstrapTokenPath != "" {
		t.Errorf("Bitwarden = %+v, BootstrapTokenPath = %q, want none", got.Bitwarden, got.BootstrapTokenPath)
	}
}

func TestLoadReadsTheBitwardenSource(t *testing.T) {
	got, err := loadString(t, validFile)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.KeyFile != "" || got.Bitwarden == nil {
		t.Errorf("KeyFile = %q, Bitwarden = %v, want the Bitwarden source alone", got.KeyFile, got.Bitwarden)
	}
}

func TestLoadRefusesBothSourcesOrNone(t *testing.T) {
	both := document(t)
	both["key_file"] = "/var/lib/example/app-key.pem"
	// Without the token path, only the pair of sources is wrong.
	delete(both, "bootstrap_token_path")
	neither := keyFileDocument(t)
	delete(neither, "key_file")
	for name, tree := range map[string]map[string]any{"both": both, "neither": neither} {
		t.Run(name, func(t *testing.T) {
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), "bitwarden") || !strings.Contains(err.Error(), "key_file") {
				t.Fatalf("Load error = %v, want one naming bitwarden and key_file", err)
			}
		})
	}
}

func TestLoadRefusesAnInvalidKeyFile(t *testing.T) {
	for name, value := range map[string]any{"relative": "keys/app.pem", "empty": "", "not a string": 3} {
		t.Run(name, func(t *testing.T) {
			tree := keyFileDocument(t)
			tree["key_file"] = value
			_, err := loadString(t, encode(t, tree))
			if err == nil || !strings.Contains(err.Error(), "key_file") {
				t.Fatalf("Load error = %v, want one naming key_file", err)
			}
		})
	}
}

func TestLoadRefusesABootstrapTokenPathWithKeyFile(t *testing.T) {
	tree := keyFileDocument(t)
	tree["bootstrap_token_path"] = "/etc/example/bootstrap-token"
	_, err := loadString(t, encode(t, tree))
	if err == nil || !strings.Contains(err.Error(), "bootstrap_token_path") {
		t.Fatalf("Load error = %v, want one naming bootstrap_token_path", err)
	}
}
