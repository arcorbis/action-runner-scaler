package logging

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
)

const (
	serviceName           = "action-runner-scaler"
	deploymentEnvironment = "ci"
	instanceIDBytes       = 16

	serviceNameKey           = "service.name"
	serviceVersionKey        = "service.version"
	serviceInstanceIDKey     = "service.instance.id"
	deploymentEnvironmentKey = "deployment.environment.name"
	processIDKey             = "process.pid"

	serviceNameVariable        = "OTEL_SERVICE_NAME"
	resourceAttributesVariable = "OTEL_RESOURCE_ATTRIBUTES"
)

// ResourceConfig holds what a resource is built from.
type ResourceConfig struct {
	// Version is the released version or the commit of the build. An empty version is left out.
	Version string
	// LookupEnv reads OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES. It is required.
	LookupEnv func(name string) (string, bool)
	// PID is the process ID.
	PID int
	// Random is the source of the instance ID. Nil reads from the system random generator.
	Random io.Reader
}

// Resource describes the process that writes the lines: service, version, instance, environment and process ID.
type Resource struct {
	attributes []slog.Attr
}

// NewResource returns the resource of the process. OTEL_RESOURCE_ATTRIBUTES, a comma-separated list of percent-encoded
// key=value pairs, overrides or adds attributes, and OTEL_SERVICE_NAME overrides the service name. A malformed list is an error.
func NewResource(config ResourceConfig) (Resource, error) {
	if config.LookupEnv == nil {
		return Resource{}, errors.New("LookupEnv is missing")
	}
	random := config.Random
	if random == nil {
		random = rand.Reader
	}
	id := make([]byte, instanceIDBytes)
	if _, err := io.ReadFull(random, id); err != nil {
		return Resource{}, fmt.Errorf("draw the instance ID: %w", err)
	}
	r := Resource{attributes: []slog.Attr{
		slog.String(serviceNameKey, serviceName),
		slog.String(serviceVersionKey, config.Version),
		slog.String(serviceInstanceIDKey, hex.EncodeToString(id)),
		slog.String(deploymentEnvironmentKey, deploymentEnvironment),
		slog.Int(processIDKey, config.PID),
	}}
	if value, ok := config.LookupEnv(resourceAttributesVariable); ok {
		pairs, err := parseAttributes(value)
		if err != nil {
			return Resource{}, err
		}
		for _, pair := range pairs {
			r.set(pair)
		}
	}
	if name, ok := config.LookupEnv(serviceNameVariable); ok && name != "" {
		r.set(slog.String(serviceNameKey, name))
	}
	return r, nil
}

// set replaces the attribute of the same key, or appends it.
func (r *Resource) set(a slog.Attr) {
	for i, existing := range r.attributes {
		if existing.Key == a.Key {
			r.attributes[i] = a
			return
		}
	}
	r.attributes = append(r.attributes, a)
}

// attr returns the resource as one group, without its empty values.
func (r Resource) attr() slog.Attr {
	var kept []slog.Attr
	for _, a := range r.attributes {
		kept = appendFlat(kept, "", a)
	}
	return slog.Attr{Key: resourceKey, Value: slog.GroupValue(kept...)}
}

// parseAttributes reads the key=value pairs of OTEL_RESOURCE_ATTRIBUTES. An error names the entry, never its value.
func parseAttributes(value string) ([]slog.Attr, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var pairs []slog.Attr
	for i, entry := range strings.Split(value, ",") {
		key, raw, ok := strings.Cut(entry, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("%s: entry %d is not key=value", resourceAttributesVariable, i+1)
		}
		decoded, err := url.PathUnescape(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("%s: the value of %s is not percent-encoded", resourceAttributesVariable, key)
		}
		pairs = append(pairs, slog.String(key, decoded))
	}
	return pairs, nil
}
