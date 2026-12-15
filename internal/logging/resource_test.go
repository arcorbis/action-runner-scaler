package logging_test

import (
	"bytes"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

// variables returns a LookupEnv over the given variables.
func variables(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

// fixedResource returns a resource of version v1.2.3, process 4242 and an instance ID drawn from zero bytes.
func fixedResource(t *testing.T) logging.Resource {
	t.Helper()
	resource, err := logging.NewResource(logging.ResourceConfig{
		Version:   "v1.2.3",
		LookupEnv: variables(nil),
		PID:       4242,
		Random:    bytes.NewReader(make([]byte, 16)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resource
}

// resourceOf returns the resource object of a line written with the resource.
func resourceOf(t *testing.T, resource logging.Resource) map[string]any {
	t.Helper()
	var buffer bytes.Buffer
	slog.New(logging.NewHandler(&buffer, resource, nil)).Info("started")
	got, ok := decode(t, &buffer)["resource"].(map[string]any)
	if !ok {
		t.Fatalf("line has no resource object: %q", buffer.String())
	}
	return got
}

func TestTheResourceNamesTheServiceItsVersionItsInstanceAndItsProcess(t *testing.T) {
	want := map[string]any{
		"service.name":                "action-runner-scaler",
		"service.version":             "v1.2.3",
		"service.instance.id":         "00000000000000000000000000000000",
		"deployment.environment.name": "ci",
		"process.pid":                 float64(4242),
	}
	if got := resourceOf(t, fixedResource(t)); !reflect.DeepEqual(got, want) {
		t.Fatalf("resource = %v, want %v", got, want)
	}
}

func TestEachResourceDrawsItsOwnInstanceID(t *testing.T) {
	config := logging.ResourceConfig{Version: "v1.2.3", LookupEnv: variables(nil), PID: 1}
	var ids []any
	for range 2 {
		resource, err := logging.NewResource(config)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, resourceOf(t, resource)["service.instance.id"])
	}
	for _, id := range ids {
		if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id.(string)) {
			t.Fatalf("instance ID %q is not 32 hex digits", id)
		}
	}
	if ids[0] == ids[1] {
		t.Fatalf("two resources share the instance ID %v", ids[0])
	}
}

func TestAnEmptyVersionIsLeftOut(t *testing.T) {
	resource, err := logging.NewResource(logging.ResourceConfig{LookupEnv: variables(nil), PID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := resourceOf(t, resource)["service.version"]; ok {
		t.Fatalf("service.version = %v, want none", got)
	}
}

func TestTheStandardVariablesOverrideTheResource(t *testing.T) {
	resource, err := logging.NewResource(logging.ResourceConfig{
		Version: "v1.2.3",
		LookupEnv: variables(map[string]string{
			"OTEL_SERVICE_NAME":        "scaler-x",
			"OTEL_RESOURCE_ATTRIBUTES": "service.name=ignored, deployment.environment.name=development,team.name=build%20tools%2Cmac",
		}),
		PID:    1,
		Random: bytes.NewReader(make([]byte, 16)),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := resourceOf(t, resource)
	want := map[string]string{
		"service.name":                "scaler-x",
		"deployment.environment.name": "development",
		"team.name":                   "build tools,mac",
		"service.version":             "v1.2.3",
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %v, want %q", key, got[key], value)
		}
	}
}

func TestAResourceNeedsLookupEnv(t *testing.T) {
	if _, err := logging.NewResource(logging.ResourceConfig{PID: 1}); err == nil || !strings.Contains(err.Error(), "LookupEnv") {
		t.Fatalf("NewResource without LookupEnv = %v, want an error naming it", err)
	}
}

func TestAMalformedResourceAttributeIsAnError(t *testing.T) {
	for _, value := range []string{"novalue", "=x", "team.name=%zz", "team.name=a,", "a=b,,c=d"} {
		_, err := logging.NewResource(logging.ResourceConfig{
			LookupEnv: variables(map[string]string{"OTEL_RESOURCE_ATTRIBUTES": value}),
			PID:       1,
		})
		if err == nil {
			t.Errorf("OTEL_RESOURCE_ATTRIBUTES=%q was accepted", value)
			continue
		}
		if !strings.Contains(err.Error(), "OTEL_RESOURCE_ATTRIBUTES") {
			t.Errorf("error %q does not name the variable", err)
		}
	}
}
