package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

var (
	organizationPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)
	// imagePattern is `<registry>[:<port>]/<path>:<tag>@sha256:<64 lowercase hex>`.
	imagePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?/[a-z0-9]+([._/-][a-z0-9]+)*:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}@sha256:[0-9a-f]{64}$`)
	// vmImagePattern is the name of a local tart VM.
	vmImagePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	// guestUserPattern is a macOS short user name.
	guestUserPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// repositoryPattern is `<owner>/<name>` of a repository.
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)
	// filePattern is a file of a repository, without a parent step.
	filePattern = regexp.MustCompile(`^([A-Za-z0-9_-][A-Za-z0-9._-]*/)*[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
)

const (
	organizationHost = "github.com"
	floatingTag      = "latest"
	// maxMacOSRunners is the number of macOS VMs that Apple's licence allows at once on one Mac.
	maxMacOSRunners = 2
	minBootTimeout  = 30 * time.Second
	maxBootTimeout  = 10 * time.Minute
	maxPort         = 65535
	// defaultRunnerGroup is the group that every repository of the organization can use.
	defaultRunnerGroup = "default"
)

// portPattern is a port number in decimal digits, without a sign.
var portPattern = regexp.MustCompile(`^[0-9]+$`)

// logLevels maps each value of log_level to its level.
var logLevels = map[string]slog.Level{"DEBUG": slog.LevelDebug, "INFO": slog.LevelInfo, "WARN": slog.LevelWarn, "ERROR": slog.LevelError}

// Config describes one host. It holds identifiers and paths, never a secret.
type Config struct {
	// OrganizationURL is `https://github.com/<org>`.
	OrganizationURL string
	// RunnerGroup is the runner group of every class that ClassGroups does not name.
	RunnerGroup string
	// ClassGroups gives a class a runner group of its own.
	ClassGroups  map[runner.ClassName]string
	Host         string
	Architecture runner.Architecture
	// Image is the runner image, pinned by tag and digest.
	Image string
	// Capacity is the CPUs and the memory that the Podman runners take together.
	Capacity runner.Capacity
	// Classes lists the Podman classes the host serves, in the order of the file. They share Capacity.
	Classes   []runner.ClassName
	GitHubApp GitHubApp
	// KeyFile is the absolute path of the App key.
	KeyFile string
	Podman  Podman
	// RunnerIdleDelay is how long a runner waits for a job before it exits.
	RunnerIdleDelay time.Duration
	// MacOS is the macOS VM backend. Nil when the host has none.
	MacOS *MacOS
	// LogLevel is the lowest level of a log line. INFO when the file sets none.
	LogLevel slog.Level
	// Metrics is the Prometheus endpoint. Nil when the host serves none.
	Metrics *Metrics
}

// Metrics describes the HTTP endpoint that serves the metrics to Prometheus.
type Metrics struct {
	// Listen is the `<host>:<port>` address the endpoint listens on.
	Listen string
}

// MacOS describes the backend that runs each runner of the macos class in a disposable tart VM.
type MacOS struct {
	// MaxRunners is the number of VMs at once, 1 or 2.
	MaxRunners int
	TartPath   string
	SSHPath    string
	SSHKeyPath string
	// Image is the local tart VM that each runner VM is cloned from.
	Image string
	// GuestUser is the macOS user that SSH logs in as.
	GuestUser string
	// BootTimeout bounds the wait for the address of a booting VM, a whole number of seconds.
	BootTimeout time.Duration
	// ImageKeeper rebuilds Image when one of its inputs changes. Nil leaves Image as it is.
	ImageKeeper *ImageKeeper
}

// ImageKeeper names what the image of the macos class is built from.
type ImageKeeper struct {
	// XcodePath is the Xcode application of the host that the image copies.
	XcodePath string
	// RecipeRepository is the `<owner>/<name>` of the repository that holds the recipe, and RecipePath the file on
	// its default branch.
	RecipeRepository string
	RecipePath       string
}

// GitHubApp identifies the GitHub App the scaler authenticates as.
type GitHubApp struct {
	ClientID       string
	InstallationID int64
}

// Podman describes the container runtime.
type Podman struct {
	Path string
	// Environment holds the `NAME=value` entries every podman process receives.
	Environment []string
	// Machine is the podman machine to start on demand. Empty means none.
	Machine string
	// MachineIdleDelay is how long the machine runs with no container. Zero when Machine is empty.
	MachineIdleDelay time.Duration
}

// file is the JSON form of Config. A pointer tells a missing field from an empty one.
type file struct {
	OrganizationURL *string           `json:"organization_url"`
	RunnerGroup     *string           `json:"runner_group"`
	ClassGroups     map[string]string `json:"class_groups"`
	Host            *string           `json:"host"`
	Architecture    *string           `json:"architecture"`
	Image           *string           `json:"image"`
	Capacity        *fileCapacity     `json:"capacity"`
	Classes         json.RawMessage   `json:"classes"`
	GitHubApp       *fileGitHubApp    `json:"github_app"`
	KeyFile         *string           `json:"key_file"`
	Podman          *filePodman       `json:"podman"`
	RunnerIdleDelay *string           `json:"runner_idle_delay"`
	MacOS           *fileMacOS        `json:"macos"`
	LogLevel        *string           `json:"log_level"`
	Metrics         *fileMetrics      `json:"metrics"`
}

type fileCapacity struct {
	CPUs      *int `json:"cpus"`
	MemoryGiB *int `json:"memory_gib"`
}

type fileMetrics struct {
	Listen *string `json:"listen"`
}

type fileGitHubApp struct {
	ClientID       *string `json:"client_id"`
	InstallationID *int64  `json:"installation_id"`
}

type filePodman struct {
	Path             *string  `json:"path"`
	Environment      []string `json:"environment"`
	Machine          *string  `json:"machine"`
	MachineIdleDelay *string  `json:"machine_idle_delay"`
}

type fileMacOS struct {
	MaxRunners  *int             `json:"max_runners"`
	TartPath    *string          `json:"tart_path"`
	SSHPath     *string          `json:"ssh_path"`
	SSHKeyPath  *string          `json:"ssh_key_path"`
	Image       *string          `json:"image"`
	GuestUser   *string          `json:"guest_user"`
	BootTimeout *string          `json:"boot_timeout"`
	ImageKeeper *fileImageKeeper `json:"image_keeper"`
}

type fileImageKeeper struct {
	XcodePath        *string `json:"xcode_path"`
	RecipeRepository *string `json:"recipe_repository"`
	RecipePath       *string `json:"recipe_path"`
}

// Load reads and validates the JSON configuration file at path. An unknown field is an error.
// Every error names the field at fault.
func Load(path string) (Config, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read configuration: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	var raw file
	if err := decoder.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("parse configuration %s: %w", path, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse configuration %s: data after the JSON object", path)
	}
	config, err := raw.validate()
	if err != nil {
		return Config{}, fmt.Errorf("configuration %s: %w", path, err)
	}
	return config, nil
}

func (f file) validate() (Config, error) {
	var config Config
	var err error
	if config.OrganizationURL, err = required("organization_url", f.OrganizationURL); err != nil {
		return Config{}, err
	}
	if err = checkOrganizationURL(config.OrganizationURL); err != nil {
		return Config{}, err
	}
	if config.RunnerGroup, err = required("runner_group", f.RunnerGroup); err != nil {
		return Config{}, err
	}
	if config.Host, err = required("host", f.Host); err != nil {
		return Config{}, err
	}
	architecture, err := required("architecture", f.Architecture)
	if err != nil {
		return Config{}, err
	}
	if config.Architecture, err = checkArchitecture(architecture); err != nil {
		return Config{}, err
	}
	if config.Image, err = required("image", f.Image); err != nil {
		return Config{}, err
	}
	if err = checkImage(config.Image); err != nil {
		return Config{}, err
	}
	if config.Capacity, err = f.Capacity.validate(); err != nil {
		return Config{}, err
	}
	if config.Classes, err = checkClasses(f.Classes, config.Capacity, config.Host); err != nil {
		return Config{}, err
	}
	if config.ClassGroups, err = checkClassGroups(f.ClassGroups, config.Classes, config.RunnerGroup); err != nil {
		return Config{}, err
	}
	if config.GitHubApp, err = f.GitHubApp.validate(); err != nil {
		return Config{}, err
	}
	if config.KeyFile, err = requiredPath("key_file", f.KeyFile); err != nil {
		return Config{}, err
	}
	if config.Podman, err = f.Podman.validate(); err != nil {
		return Config{}, err
	}
	if config.RunnerIdleDelay, err = requiredDuration("runner_idle_delay", f.RunnerIdleDelay); err != nil {
		return Config{}, err
	}
	if config.MacOS, err = f.MacOS.validate(); err != nil {
		return Config{}, err
	}
	if config.LogLevel, err = checkLogLevel(f.LogLevel); err != nil {
		return Config{}, err
	}
	if config.Metrics, err = f.Metrics.validate(); err != nil {
		return Config{}, err
	}
	return config, nil
}

// GroupOf returns the runner group of a class.
func (c Config) GroupOf(class runner.ClassName) string {
	if group, ok := c.ClassGroups[class]; ok {
		return group
	}
	return c.RunnerGroup
}

// checkClassGroups returns the runner group of each class that has its own. A class whose jobs start containers must
// have one other than the shared one: its group is what limits the repositories that can reach it.
func checkClassGroups(groups map[string]string, classes []runner.ClassName, shared string) (map[runner.ClassName]string, error) {
	var result map[runner.ClassName]string
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		if !slices.Contains(classes, runner.ClassName(name)) {
			return nil, fmt.Errorf("class_groups names %q, which classes does not list", name)
		}
		if groups[name] == "" {
			return nil, fmt.Errorf("class_groups.%s is empty", name)
		}
		if result == nil {
			result = make(map[runner.ClassName]string, len(groups))
		}
		result[runner.ClassName(name)] = groups[name]
	}
	for _, name := range classes {
		class, err := runner.LookupClass(string(name))
		if err != nil {
			return nil, fmt.Errorf("classes: %w", err)
		}
		if !class.StartsContainers {
			continue
		}
		group, ok := result[name]
		if !ok {
			return nil, fmt.Errorf("class_groups.%s is missing: the jobs of this class start containers, so it needs a runner group of its own", name)
		}
		if group == shared || strings.EqualFold(group, defaultRunnerGroup) {
			return nil, fmt.Errorf("class_groups.%s is %q, which other repositories can use: the class needs a runner group of its own", name, group)
		}
	}
	return result, nil
}

// checkLogLevel returns INFO for an absent log_level.
func checkLogLevel(value *string) (slog.Level, error) {
	if value == nil {
		return slog.LevelInfo, nil
	}
	level, ok := logLevels[*value]
	if !ok {
		return 0, fmt.Errorf("log_level %q is none of DEBUG, INFO, WARN and ERROR", *value)
	}
	return level, nil
}

// validate returns nil for an absent metrics object. Its errors never hold the address.
func (m *fileMetrics) validate() (*Metrics, error) {
	if m == nil {
		return nil, nil
	}
	listen, err := required("metrics.listen", m.Listen)
	if err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil || host == "" {
		return nil, errors.New("metrics.listen is not <host>:<port>")
	}
	number, err := strconv.Atoi(port)
	if !portPattern.MatchString(port) || err != nil || number < 1 || number > maxPort {
		return nil, fmt.Errorf("metrics.listen has a port outside 1 to %d", maxPort)
	}
	return &Metrics{Listen: listen}, nil
}

// validate returns nil for an absent macos object.
func (m *fileMacOS) validate() (*MacOS, error) {
	if m == nil {
		return nil, nil
	}
	if m.MaxRunners == nil {
		return nil, errors.New("macos.max_runners is missing")
	}
	if *m.MaxRunners < 1 || *m.MaxRunners > maxMacOSRunners {
		return nil, fmt.Errorf("macos.max_runners is %d, want 1 to %d", *m.MaxRunners, maxMacOSRunners)
	}
	result := MacOS{MaxRunners: *m.MaxRunners}
	var err error
	for _, path := range []struct {
		field  string
		value  *string
		target *string
	}{
		{"macos.tart_path", m.TartPath, &result.TartPath},
		{"macos.ssh_path", m.SSHPath, &result.SSHPath},
		{"macos.ssh_key_path", m.SSHKeyPath, &result.SSHKeyPath},
	} {
		if *path.target, err = requiredPath(path.field, path.value); err != nil {
			return nil, err
		}
	}
	if result.Image, err = matching("macos.image", m.Image, vmImagePattern); err != nil {
		return nil, err
	}
	if result.GuestUser, err = matching("macos.guest_user", m.GuestUser, guestUserPattern); err != nil {
		return nil, err
	}
	if result.BootTimeout, err = requiredDuration("macos.boot_timeout", m.BootTimeout); err != nil {
		return nil, err
	}
	if result.BootTimeout < minBootTimeout || result.BootTimeout > maxBootTimeout || result.BootTimeout%time.Second != 0 {
		return nil, fmt.Errorf("macos.boot_timeout is %s, want whole seconds from %s to %s", result.BootTimeout, minBootTimeout, maxBootTimeout)
	}
	if result.ImageKeeper, err = m.ImageKeeper.validate(); err != nil {
		return nil, err
	}
	return &result, nil
}

// validate returns nil for an absent image_keeper object.
func (k *fileImageKeeper) validate() (*ImageKeeper, error) {
	if k == nil {
		return nil, nil
	}
	var result ImageKeeper
	var err error
	if result.XcodePath, err = requiredPath("macos.image_keeper.xcode_path", k.XcodePath); err != nil {
		return nil, err
	}
	for _, field := range []struct {
		name    string
		value   *string
		pattern *regexp.Regexp
		target  *string
	}{
		{"macos.image_keeper.recipe_repository", k.RecipeRepository, repositoryPattern, &result.RecipeRepository},
		{"macos.image_keeper.recipe_path", k.RecipePath, filePattern, &result.RecipePath},
	} {
		if *field.target, err = matching(field.name, field.value, field.pattern); err != nil {
			return nil, err
		}
	}
	return &result, nil
}

func (g *fileGitHubApp) validate() (GitHubApp, error) {
	if g == nil {
		return GitHubApp{}, errors.New("github_app is missing")
	}
	clientID, err := required("github_app.client_id", g.ClientID)
	if err != nil {
		return GitHubApp{}, err
	}
	if g.InstallationID == nil {
		return GitHubApp{}, errors.New("github_app.installation_id is missing")
	}
	if *g.InstallationID < 1 {
		return GitHubApp{}, fmt.Errorf("github_app.installation_id is %d, want at least 1", *g.InstallationID)
	}
	return GitHubApp{ClientID: clientID, InstallationID: *g.InstallationID}, nil
}

func (p *filePodman) validate() (Podman, error) {
	if p == nil {
		return Podman{}, errors.New("podman is missing")
	}
	path, err := requiredPath("podman.path", p.Path)
	if err != nil {
		return Podman{}, err
	}
	if len(p.Environment) == 0 {
		return Podman{}, errors.New("podman.environment is missing or empty")
	}
	for _, entry := range p.Environment {
		if name, _, found := strings.Cut(entry, "="); !found || name == "" {
			return Podman{}, fmt.Errorf("podman.environment entry %q is not NAME=value", entry)
		}
	}
	result := Podman{Path: path, Environment: p.Environment}
	if p.Machine == nil || *p.Machine == "" {
		if p.MachineIdleDelay != nil {
			return Podman{}, errors.New("podman.machine_idle_delay is set without podman.machine")
		}
		return result, nil
	}
	result.Machine = *p.Machine
	// Without a connection, podman uses the default one of the user, which another machine can take over.
	if !slices.ContainsFunc(p.Environment, namesConnection) {
		result.Environment = append(slices.Clone(p.Environment), "CONTAINER_CONNECTION="+result.Machine)
	}
	if result.MachineIdleDelay, err = requiredDuration("podman.machine_idle_delay", p.MachineIdleDelay); err != nil {
		return Podman{}, err
	}
	return result, nil
}

// namesConnection reports whether the environment entry selects the Podman service.
func namesConnection(entry string) bool {
	name, _, _ := strings.Cut(entry, "=")
	return name == "CONTAINER_CONNECTION" || name == "CONTAINER_HOST"
}

func required(field string, value *string) (string, error) {
	if value == nil || *value == "" {
		return "", fmt.Errorf("%s is missing", field)
	}
	return *value, nil
}

func matching(field string, value *string, pattern *regexp.Regexp) (string, error) {
	text, err := required(field, value)
	if err != nil {
		return "", err
	}
	if !pattern.MatchString(text) {
		return "", fmt.Errorf("%s %q does not match %s", field, text, pattern)
	}
	return text, nil
}

func requiredPath(field string, value *string) (string, error) {
	path, err := required(field, value)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s %q is not absolute", field, path)
	}
	return path, nil
}

func requiredDuration(field string, value *string) (time.Duration, error) {
	text, err := required(field, value)
	if err != nil {
		return 0, err
	}
	delay, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", field, err)
	}
	if delay <= 0 {
		return 0, fmt.Errorf("%s is %s, want more than zero", field, text)
	}
	return delay, nil
}

func checkOrganizationURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("organization_url %q: %w", value, err)
	}
	organization := strings.TrimPrefix(parsed.Path, "/")
	if parsed.Scheme != "https" || parsed.Host != organizationHost || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery ||
		!strings.HasPrefix(parsed.Path, "/") || !organizationPattern.MatchString(organization) {
		return fmt.Errorf("organization_url %q is not https://%s/<organization>", value, organizationHost)
	}
	return nil
}

func checkArchitecture(value string) (runner.Architecture, error) {
	switch architecture := runner.Architecture(value); architecture {
	case runner.ARM64, runner.X64:
		return architecture, nil
	}
	return "", fmt.Errorf("architecture %q is neither %s nor %s", value, runner.ARM64, runner.X64)
}

func checkImage(value string) error {
	if !imagePattern.MatchString(value) {
		return fmt.Errorf("image %q is not <registry>/<path>:<tag>@sha256:<64 lowercase hex>", value)
	}
	named, _, _ := strings.Cut(value, "@")
	if named[strings.LastIndex(named, ":")+1:] == floatingTag {
		return fmt.Errorf("image %q is not pinned: tag %q moves", value, floatingTag)
	}
	return nil
}

// validate returns the capacity, each field at least 1.
func (c *fileCapacity) validate() (runner.Capacity, error) {
	if c == nil {
		return runner.Capacity{}, errors.New("capacity is missing")
	}
	var capacity runner.Capacity
	for _, field := range []struct {
		name   string
		value  *int
		target *int
	}{
		{"capacity.cpus", c.CPUs, &capacity.CPUs},
		{"capacity.memory_gib", c.MemoryGiB, &capacity.MemoryGiB},
	} {
		if field.value == nil {
			return runner.Capacity{}, fmt.Errorf("%s is missing", field.name)
		}
		if *field.value < 1 {
			return runner.Capacity{}, fmt.Errorf("%s is %d, want at least 1", field.name, *field.value)
		}
		*field.target = *field.value
	}
	return capacity, nil
}

// checkClasses decodes the list of classes, refuses the map of maxima of the releases before 3.0.0, a class that
// runs in no container and a class whose runner does not fit in the capacity, and validates the host with the
// runner name of each class.
func checkClasses(raw json.RawMessage, capacity runner.Capacity, host string) ([]runner.ClassName, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New("classes is missing")
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '{' {
		return nil, errors.New("classes is a list of class names since 3.0.0, not a map of class to maximum: " +
			"capacity gives the CPUs and the memory that the listed classes share")
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, errors.New("classes is not a list of class names")
	}
	classes := make([]runner.ClassName, 0, len(names))
	for _, name := range names {
		classes = append(classes, runner.ClassName(name))
	}
	if _, err := runner.NewAllocator(runner.AllocatorConfig{Capacity: capacity, Classes: classes}); err != nil {
		return nil, fmt.Errorf("classes: %w", err)
	}
	for _, class := range classes {
		// A zero reader gives a name of the final length; the suffix itself is not used.
		if _, err := runner.NewName(host, class, bytes.NewReader(make([]byte, 16))); err != nil {
			return nil, fmt.Errorf("host: %w", err)
		}
	}
	return classes, nil
}
