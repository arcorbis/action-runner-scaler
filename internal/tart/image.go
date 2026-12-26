package tart

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The scripts that run in the guest, each given to sh on its standard input.
var (
	//go:embed guest/grow-disk.sh
	growDiskScript string
	//go:embed guest/provision.sh
	provisionScript string
	//go:embed guest/verify.sh
	verifyScript string
)

// The programs of the host that a build runs beside tart and ssh.
const (
	plutilPath = "/usr/bin/plutil"
	keygenPath = "/usr/bin/ssh-keygen"
	tarPath    = "/usr/bin/tar"
)

// unpackXcode takes the tar stream of Xcode in the guest. A stream keeps the relative symlinks of the frameworks,
// which a tart shared folder resolves in a loop.
const unpackXcode = "sudo -n rm -rf /Applications/Xcode.app && sudo -n mkdir /Applications/Xcode.app && sudo -n tar -C /Applications/Xcode.app -xpf -"

// ImageInputs is what the image of the macOS runner is built from.
type ImageInputs struct {
	XcodeVersion string `json:"xcode_version"`
	XcodeBuild   string `json:"xcode_build"`
	// BaseImage is the OCI image, pinned by digest and without a tag.
	BaseImage     string `json:"base_image"`
	RunnerVersion string `json:"runner_version"`
	RunnerSHA256  string `json:"runner_sha256"`
}

// StepError is the failure of one step of a build.
type StepError struct {
	// Step is fixed words.
	Step string
	Err  error
}

func (e *StepError) Error() string { return e.SafeMessage() + ": " + e.Err.Error() }

// Unwrap returns the failure of the command of the step.
func (e *StepError) Unwrap() error { return e.Err }

// SafeMessage names the step.
func (e *StepError) SafeMessage() string { return "image step " + e.Step }

// Builder builds, verifies and swaps the image of a runtime.
type Builder struct {
	runtime *Runtime
	xcode   string
	cpus    int
}

// NewBuilder returns a builder that copies the Xcode application at xcode into the image, and gives each VM of a
// build cpus CPUs.
func NewBuilder(runtime *Runtime, xcode string, cpus int) (*Builder, error) {
	if runtime == nil || !filepath.IsAbs(xcode) || cpus < 1 {
		return nil, errors.New("the image builder needs a runtime, an absolute Xcode path and at least one CPU")
	}
	return &Builder{runtime: runtime, xcode: xcode, cpus: cpus}, nil
}

// Xcode returns the version and the build number of the Xcode of the host.
func (b *Builder) Xcode(ctx context.Context) (version, build string, err error) {
	for _, field := range []struct {
		key    string
		target *string
	}{{"CFBundleShortVersionString", &version}, {"ProductBuildVersion", &build}} {
		output, err := b.commands().Output(ctx, plutilPath, "-extract", field.key, "raw", "-o", "-",
			filepath.Join(b.xcode, "Contents", "version.plist"))
		if err != nil {
			return "", "", fmt.Errorf("read the version of Xcode: %w", err)
		}
		*field.target = strings.TrimSpace(output)
	}
	return version, build, nil
}

// HasImage reports whether the image in service exists.
func (b *Builder) HasImage(ctx context.Context) (bool, error) {
	return b.exists(ctx, b.image())
}

// RecoverImage deletes what an interrupted build or swap left, and gives the image its name back when a swap moved it
// and put no other in its place.
func (b *Builder) RecoverImage(ctx context.Context) error {
	err := b.discard(ctx, b.image()+candidateSuffix, b.image()+verifySuffix)
	present, listErr := b.HasImage(ctx)
	if listErr != nil {
		return errors.Join(err, listErr)
	}
	previous := b.image() + previousSuffix
	if present {
		return errors.Join(err, b.discard(ctx, previous))
	}
	moved, listErr := b.exists(ctx, previous)
	if listErr != nil || !moved {
		return errors.Join(err, listErr)
	}
	return errors.Join(err, b.rename(ctx, previous, b.image()))
}

// BuildImage builds a candidate from the inputs and verifies a clone of it. A failure deletes both VMs.
// Each failure is a StepError.
func (b *Builder) BuildImage(ctx context.Context, inputs ImageInputs) (err error) {
	candidate, verification := b.image()+candidateSuffix, b.image()+verifySuffix
	step := "key"
	defer func() {
		if err == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		err = &StepError{Step: step, Err: errors.Join(err, b.discard(cleanup, verification, candidate))}
	}()
	key, err := b.commands().Output(ctx, keygenPath, "-y", "-f", b.runtime.config.SSHKeyPath)
	if err != nil {
		return err
	}
	step = "cleanup"
	if err := b.discard(ctx, verification, candidate); err != nil {
		return err
	}
	step = "clone"
	if err := b.tart(ctx, "clone", inputs.BaseImage, candidate); err != nil {
		return err
	}
	step = "configure"
	cpus, err := b.cpusOf(ctx, candidate)
	if err != nil {
		return err
	}
	if err := b.tart(ctx, "set", candidate, "--cpu", strconv.Itoa(b.cpus), "--disk-size", imageDiskGB); err != nil {
		return err
	}
	step = "boot"
	stopped, err := b.boot(ctx, candidate)
	if err != nil {
		return err
	}
	step = "grow the disk"
	if err := b.guest(ctx, growDiskScript, candidate); err != nil {
		return err
	}
	step = "copy Xcode"
	if err := b.commands().Pipe(ctx, []string{tarPath, "-C", b.xcode, "-cf", "-", "."},
		[]string{b.runtime.config.TartPath, "exec", "-i", candidate, "/bin/sh", "-c", unpackXcode}); err != nil {
		return err
	}
	step = "provision"
	if err := b.guest(ctx, provisionScript, candidate,
		"--", inputs.XcodeVersion, inputs.RunnerVersion, inputs.RunnerSHA256, strings.TrimSpace(key)); err != nil {
		return err
	}
	step = "stop"
	if err := b.shutDown(ctx, candidate, stopped); err != nil {
		return err
	}
	// The runners are clones of the image: it keeps the CPUs of its base image.
	if err := b.tart(ctx, "set", candidate, "--cpu", strconv.Itoa(cpus)); err != nil {
		return err
	}
	step = "verify"
	if err := b.verify(ctx, candidate, verification); err != nil {
		return err
	}
	step = "cleanup"
	return b.discard(ctx, verification)
}

// verify boots a clone of the candidate and runs the verification script over SSH, as a job reaches its runner.
func (b *Builder) verify(ctx context.Context, candidate, clone string) error {
	if err := b.tart(ctx, "clone", candidate, clone); err != nil {
		return err
	}
	if err := b.tart(ctx, "set", clone, "--cpu", strconv.Itoa(b.cpus)); err != nil {
		return err
	}
	if _, err := b.boot(ctx, clone); err != nil {
		return err
	}
	config := b.runtime.config
	output, err := b.commands().Output(ctx, config.TartPath, "ip", "--wait", strconv.Itoa(int(config.BootTimeout/time.Second)), clone)
	if err != nil {
		return err
	}
	address, err := netip.ParseAddr(strings.TrimSpace(output))
	if err != nil {
		return err
	}
	if err := b.await(ctx, nil, config.SSHPath, b.runtime.sshArguments(address, "true")...); err != nil {
		return err
	}
	_, err = b.commands().Input(ctx, verifyScript, config.SSHPath, b.runtime.sshArguments(address, "/bin/sh", "-s")...)
	return err
}

// boot starts the VM and waits for its guest agent. The channel receives the exit of the VM.
func (b *Builder) boot(ctx context.Context, name string) (<-chan int, error) {
	exited, err := b.commands().Start(b.runtime.config.TartPath, []string{"run", "--no-graphics", name}, "", nil)
	if err != nil {
		return nil, err
	}
	return exited, b.await(ctx, exited, b.runtime.config.TartPath, "exec", name, "/usr/bin/true")
}

// await runs the program until it succeeds, for the boot timeout at most. It fails once exited reports the end of
// the VM.
func (b *Builder) await(ctx context.Context, exited <-chan int, path string, arguments ...string) error {
	ctx, cancel := context.WithTimeout(ctx, b.runtime.config.BootTimeout)
	defer cancel()
	for {
		_, err := b.commands().Output(ctx, path, arguments...)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the guest did not answer: %w", errors.Join(ctx.Err(), err))
		case <-exited:
			return fmt.Errorf("the vm stopped before its guest answered: %w", err)
		case <-time.After(guestPollInterval):
		}
	}
}

// shutDown stops the VM and waits for the end of its process, which releases its disk.
func (b *Builder) shutDown(ctx context.Context, name string, exited <-chan int) error {
	if err := b.tart(ctx, "stop", name); err != nil {
		return err
	}
	select {
	case <-exited:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SwapImage gives the candidate the name of the image and deletes the image it replaces. No runner clones the image
// meanwhile. A failure keeps the image in service.
func (b *Builder) SwapImage(ctx context.Context) error {
	unlock, err := b.runtime.lockImage(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	image, previous := b.image(), b.image()+previousSuffix
	if err := b.discard(ctx, previous); err != nil {
		return err
	}
	present, err := b.HasImage(ctx)
	if err != nil {
		return err
	}
	if present {
		if err := b.rename(ctx, image, previous); err != nil {
			return err
		}
	}
	if err := b.rename(ctx, image+candidateSuffix, image); err != nil {
		if present {
			err = errors.Join(err, b.rename(context.WithoutCancel(ctx), previous, image))
		}
		return err
	}
	// The new image serves. A previous image that stays is deleted at the next start or swap.
	_ = b.discard(ctx, previous)
	return nil
}

// guest runs the script in the VM through its guest agent, with arguments for its shell.
func (b *Builder) guest(ctx context.Context, script, name string, arguments ...string) error {
	_, err := b.commands().Input(ctx, script, b.runtime.config.TartPath,
		append([]string{"exec", "-i", name, "/bin/sh", "-s"}, arguments...)...)
	return err
}

// cpusOf returns the CPUs of the VM.
func (b *Builder) cpusOf(ctx context.Context, name string) (int, error) {
	output, err := b.commands().Output(ctx, b.runtime.config.TartPath, "get", name, "--format", "json")
	if err != nil {
		return 0, err
	}
	var settings struct {
		CPU int `json:"CPU"`
	}
	if err := json.Unmarshal([]byte(output), &settings); err != nil || settings.CPU < 1 {
		return 0, errors.New("read the cpus of the vm")
	}
	return settings.CPU, nil
}

func (b *Builder) discard(ctx context.Context, names ...string) error {
	var failures []error
	for _, name := range names {
		failures = append(failures, b.runtime.remove(ctx, name))
	}
	return errors.Join(failures...)
}

func (b *Builder) exists(ctx context.Context, name string) (bool, error) {
	vms, err := b.runtime.list(ctx)
	if err != nil {
		return false, fmt.Errorf("find vm %s: %w", name, err)
	}
	return slices.ContainsFunc(vms, func(v vm) bool { return v.Source == "local" && v.Name == name }), nil
}

func (b *Builder) rename(ctx context.Context, from, to string) error {
	return b.tart(ctx, "rename", from, to)
}

func (b *Builder) tart(ctx context.Context, arguments ...string) error {
	_, err := b.commands().Output(ctx, b.runtime.config.TartPath, arguments...)
	return err
}

func (b *Builder) image() string      { return b.runtime.config.Image }
func (b *Builder) commands() Commands { return b.runtime.config.Commands }
