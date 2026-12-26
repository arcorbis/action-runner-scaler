package tart_test

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/tart"
	"github.com/arcorbis/action-runner-scaler/internal/tart/tarttest"
)

const (
	candidate = image + "-candidate"
	verify    = image + "-verify"
	previous  = image + "-previous"
	xcodePath = "/opt/invented/Xcode.app"
	baseImage = "registry.example.test/invented/base@sha256:0123"
	publicKey = "ssh-ed25519 AAAAinvented"
)

var (
	keygen     = "/usr/bin/ssh-keygen -y -f " + keyPath
	login      = sshPath + " -i " + keyPath + " -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ServerAliveInterval=15 -o ServerAliveCountMax=4 " + guestUser + "@" + address
	copyXcode  = "/usr/bin/tar -C " + xcodePath + " -cf - . | " + tartPath + " exec -i " + candidate + " /bin/sh -c sudo -n rm -rf /Applications/Xcode.app && sudo -n mkdir /Applications/Xcode.app && sudo -n tar -C /Applications/Xcode.app -xpf -"
	grow       = tartPath + " exec -i " + candidate + " /bin/sh -s"
	provision  = tartPath + " exec -i " + candidate + " /bin/sh -s -- 27.3 v2.0.0 abcd " + publicKey
	guestTest  = login + " /bin/sh -s"
	ready      = tartPath + " exec " + candidate + " /usr/bin/true"
	cloneBase  = tartPath + " clone " + baseImage + " " + candidate
	bootVerify = tartPath + " run --no-graphics " + verify
)

var imageInputs = tart.ImageInputs{XcodeVersion: "27.3", XcodeBuild: "A1", BaseImage: baseImage, RunnerVersion: "v2.0.0", RunnerSHA256: "abcd"}

// builderRig is a builder over fake commands, on a host that has the image.
func builderRig(t *testing.T) (*tart.Builder, rig) {
	t.Helper()
	r := newRig(t)
	r.commands.Image = image
	r.commands.Outputs = map[string]string{keygen: publicKey + "\n"}
	builder, err := tart.NewBuilder(r.runtime, xcodePath, 5)
	if err != nil {
		t.Fatal(err)
	}
	return builder, r
}

// without returns the calls but the lists.
func without(calls []string) []string {
	return slices.DeleteFunc(calls, func(call string) bool { return call == list })
}

func TestABuildRunsTheseCommandsInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		builder, r := builderRig(t)
		if err := builder.BuildImage(context.Background(), imageInputs); err != nil {
			t.Fatal(err)
		}
		want := []string{
			keygen,
			cloneBase,
			tartPath + " get " + candidate + " --format json",
			tartPath + " set " + candidate + " --cpu 5 --disk-size 100",
			tartPath + " run --no-graphics " + candidate,
			ready,
			grow,
			copyXcode,
			provision,
			tartPath + " stop " + candidate,
			tartPath + " set " + candidate + " --cpu 4",
			tartPath + " clone " + candidate + " " + verify,
			tartPath + " set " + verify + " --cpu 5",
			bootVerify,
			tartPath + " exec " + verify + " /usr/bin/true",
			tartPath + " ip --wait 120 " + verify,
			login + " true",
			guestTest,
			tartPath + " stop " + verify,
			tartPath + " delete " + verify,
		}
		if got := without(r.commands.Calls()); !slices.Equal(got, want) {
			t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if got := r.commands.VMs(); !slices.Equal(got, []string{candidate}) {
			t.Errorf("vms = %q, want the candidate alone", got)
		}
		inputs := r.commands.Inputs()
		for i, part := range []string{"diskutil apfs resizeContainer", "xcodebuild -license accept", "swift test"} {
			if len(inputs) != 3 || !strings.Contains(inputs[i].Input, part) {
				t.Fatalf("input %d of %d does not hold %q", i, len(inputs), part)
			}
		}
		if !strings.Contains(inputs[2].Input, "simctl bootstatus") {
			t.Error("the verification boots no simulator")
		}
	})
}

func TestAFailedStepLeavesNoCandidate(t *testing.T) {
	for step, call := range map[string]string{
		"key": keygen, "clone": cloneBase, "configure": tartPath + " set " + candidate + " --cpu 5 --disk-size 100",
		"boot": tartPath + " run --no-graphics " + candidate, "grow the disk": grow, "copy Xcode": copyXcode,
		"provision": provision, "stop": tartPath + " set " + candidate + " --cpu 4", "verify": guestTest,
	} {
		t.Run(step, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				builder, r := builderRig(t)
				r.commands.Errs[call] = errors.New("canary")
				err := builder.BuildImage(context.Background(), imageInputs)
				var failed *tart.StepError
				if !errors.As(err, &failed) || failed.Step != step {
					t.Fatalf("error = %v, want one of step %q", err, step)
				}
				if got := r.commands.VMs(); len(got) != 0 {
					t.Errorf("vms = %q, want none", got)
				}
				if slices.ContainsFunc(r.commands.Calls(), func(c string) bool {
					return c == tartPath+" delete "+image || strings.HasPrefix(c, tartPath+" rename")
				}) {
					t.Error("the image in service was touched")
				}
			})
		})
	}
}

func TestAGuestThatNeverAnswersEndsTheBuildAfterTheBootTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		builder, r := builderRig(t)
		r.commands.Errs[ready] = errors.New("canary")
		start := time.Now()
		if err := builder.BuildImage(context.Background(), imageInputs); err == nil {
			t.Fatal("the build succeeded")
		}
		if got := time.Since(start); got != boot {
			t.Errorf("the build waited %s, want %s", got, boot)
		}
	})
}

func TestACancelledBuildDeletesItsCandidate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		builder, r := builderRig(t)
		r.commands.Hang = map[string]bool{copyXcode: true}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := builder.BuildImage(ctx, imageInputs); err == nil {
			t.Fatal("the build succeeded")
		}
		if got := r.commands.VMs(); len(got) != 0 {
			t.Errorf("vms = %q, want none", got)
		}
	})
}

// The disk of a VM is free once its process ended, so the build waits for that end.
func TestABuildWaitsForTheEndOfTheStoppedVM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		builder, r := builderRig(t)
		r.commands.Linger = true
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		err := builder.BuildImage(ctx, imageInputs)
		var failed *tart.StepError
		if !errors.As(err, &failed) || failed.Step != "stop" {
			t.Fatalf("error = %v, want one of step %q", err, "stop")
		}
	})
}

func TestABuildStartsWithoutTheLeftoversOfAnEarlierOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		builder, r := builderRig(t)
		r.commands.AddVM(candidate)
		r.commands.AddVM(verify)
		if err := builder.BuildImage(context.Background(), imageInputs); err != nil {
			t.Fatal(err)
		}
		calls := r.commands.Calls()
		for _, name := range []string{candidate, verify} {
			removed := slices.Index(calls, tartPath+" delete "+name)
			if removed < 0 || removed > slices.Index(calls, cloneBase) {
				t.Errorf("%s was not deleted before the clone", name)
			}
		}
	})
}

func TestASwapRenamesTheCandidateToTheStableName(t *testing.T) {
	builder, r := builderRig(t)
	r.commands.AddStoppedVM(image)
	r.commands.AddStoppedVM(candidate)
	r.commands.Image = "other"
	if err := builder.SwapImage(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		tartPath + " rename " + image + " " + previous,
		tartPath + " rename " + candidate + " " + image,
		tartPath + " stop " + previous,
		tartPath + " delete " + previous,
	}
	if got := without(r.commands.Calls()); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
	if got := r.commands.VMs(); !slices.Equal(got, []string{image}) {
		t.Errorf("vms = %q, want the image", got)
	}
}

func TestASwapThatCannotRenameTheCandidateKeepsTheImage(t *testing.T) {
	builder, r := builderRig(t)
	r.commands.AddStoppedVM(image)
	r.commands.AddStoppedVM(candidate)
	r.commands.Image = "other"
	r.commands.Errs[tartPath+" rename "+candidate+" "+image] = errors.New("canary")
	if err := builder.SwapImage(context.Background()); err == nil {
		t.Fatal("the swap succeeded")
	}
	if got := r.commands.VMs(); !slices.Equal(got, []string{image, candidate}) {
		t.Errorf("vms = %q, want the image and the candidate", got)
	}
}

func TestTheFirstSwapNeedsNoImage(t *testing.T) {
	builder, r := builderRig(t)
	r.commands.Image = "other"
	r.commands.AddStoppedVM(candidate)
	if present, err := builder.HasImage(context.Background()); err != nil || present {
		t.Fatalf("HasImage = %t, %v, want false", present, err)
	}
	if err := builder.SwapImage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if present, err := builder.HasImage(context.Background()); err != nil || !present {
		t.Errorf("HasImage = %t, %v, want true", present, err)
	}
}

func TestRecoveryRestoresAnImageThatAnInterruptedSwapMoved(t *testing.T) {
	builder, r := builderRig(t)
	r.commands.Image = "other"
	r.commands.AddStoppedVM(previous)
	r.commands.AddVM(candidate)
	if err := builder.RecoverImage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.commands.VMs(); !slices.Equal(got, []string{image}) {
		t.Errorf("vms = %q, want the image", got)
	}
}

func TestRecoveryDeletesThePreviousImageBesideTheImage(t *testing.T) {
	builder, r := builderRig(t)
	r.commands.Image = "other"
	r.commands.AddStoppedVM(image)
	r.commands.AddStoppedVM(previous)
	if err := builder.RecoverImage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.commands.VMs(); !slices.Equal(got, []string{image}) {
		t.Errorf("vms = %q, want the image", got)
	}
}

// A runner that starts during a swap clones once the swap ended, so it never clones a missing image.
func TestARunnerStartWaitsForTheSwap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		builder, r := builderRig(t)
		r.commands.Image = "other"
		r.commands.AddStoppedVM(image)
		r.commands.AddStoppedVM(candidate)
		r.commands.Delay = map[string]time.Duration{tartPath + " rename " + candidate + " " + image: time.Minute}
		swapped := make(chan error, 1)
		go func() { swapped <- builder.SwapImage(context.Background()) }()
		time.Sleep(time.Second)
		go func() { _, _ = r.runtime.Run(context.Background(), request()) }()
		synctest.Wait()
		if slices.Contains(r.commands.Calls(), clone) {
			t.Error("the runner cloned during the swap")
		}
		if err := <-swapped; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !slices.Contains(r.commands.Calls(), clone) {
			t.Error("the runner never cloned")
		}
		for n := range r.commands.Starts() {
			r.commands.End(n, 0)
		}
	})
}

func TestTheXcodeOfTheHostIsReadFromItsVersionFile(t *testing.T) {
	builder, r := builderRig(t)
	plist := " raw -o - " + filepath.Join(xcodePath, "Contents", "version.plist")
	r.commands.Outputs["/usr/bin/plutil -extract CFBundleShortVersionString"+plist] = "27.3\n"
	r.commands.Outputs["/usr/bin/plutil -extract ProductBuildVersion"+plist] = "27C1\n"
	version, build, err := builder.Xcode(context.Background())
	if err != nil || version != "27.3" || build != "27C1" {
		t.Errorf("Xcode = %q, %q, %v", version, build, err)
	}
}

func TestEachGuestScriptParses(t *testing.T) {
	scripts, err := filepath.Glob("guest/*.sh")
	if err != nil || len(scripts) != 3 {
		t.Fatalf("scripts = %q, %v", scripts, err)
	}
	for _, script := range scripts {
		if output, err := exec.Command("/bin/sh", "-n", script).CombinedOutput(); err != nil {
			t.Errorf("%s: %s", script, output)
		}
	}
}

var _ tart.Commands = (*tarttest.Commands)(nil)
