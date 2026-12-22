package tart_test

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/tart"
)

// counter records the counts that a runtime reports.
type counter struct {
	mu         sync.Mutex
	nonZero    map[runner.ClassName]int
	tartErrors int
}

func (c *counter) NonZeroExit(class runner.ClassName) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nonZero == nil {
		c.nonZero = map[runner.ClassName]int{}
	}
	c.nonZero[class]++
}

func (c *counter) TartError(error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tartErrors++
}

// superviseScripts writes a tart and an ssh script into a new home directory, where a file named clone stands for
// the VM, and returns a runtime that runs them. ssh ends with 6 when it holds file descriptor 3, the ready pipe of the
// supervisor, and with sshExit otherwise. A deletion fails when deleteFails is set.
func superviseScripts(t *testing.T, sshExit int, deleteFails bool) (*tart.Runtime, tart.System) {
	t.Helper()
	home := t.TempDir()
	deletion := `/bin/rm "$HOME/clone"`
	if deleteFails {
		deletion = "exit 1"
	}
	scripts := map[string]string{
		"tart": `#!/bin/sh
case "$1" in
list)
  if [ -e "$HOME/clone" ]; then
    echo '[{"Name":"invented-host-macos-0a1b2c3d","Source":"local","State":"running"}]'
  else
    echo '[]'
  fi ;;
delete) ` + deletion + ` ;;
esac
`,
		"ssh": fmt.Sprintf("#!/bin/sh\nIFS= read -r jit\nif { true >&3; } 2>/dev/null; then exit 6; fi\nexit %d\n", sshExit),
	}
	for path, script := range scripts {
		if err := os.WriteFile(filepath.Join(home, path), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "clone"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	system := tart.System{Environment: []string{"HOME=" + home}}
	config := validConfig(system)
	config.TartPath = filepath.Join(home, "tart")
	config.SSHPath = filepath.Join(home, "ssh")
	runtime, err := tart.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return runtime, system
}

func TestTheParentCountsTheEndThatTheSupervisorReports(t *testing.T) {
	for _, c := range []struct {
		name        string
		sshExit     int
		deleteFails bool
		nonZero     int
		tartErrors  int
	}{
		{"clean end", 0, false, 0, 0},
		{"runner failed", 7, false, 1, 0},
		{"removal failed", 0, true, 0, 1},
		{"both failed", 7, true, 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			runtime, system := superviseScripts(t, c.sshExit, c.deleteFails)
			counts := &counter{}
			runtime.Metrics = counts
			exited, err := system.Supervise(runtime, netip.MustParseAddr(address), request())
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
			case <-time.After(childLimit):
				t.Fatal("the supervisor did not end")
			}
			counts.mu.Lock()
			defer counts.mu.Unlock()
			if counts.nonZero["macos"] != c.nonZero || len(counts.nonZero) > 1 || counts.tartErrors != c.tartErrors {
				t.Errorf("non-zero exits %v and %d tart errors, want %d for macos and %d", counts.nonZero, counts.tartErrors, c.nonZero, c.tartErrors)
			}
		})
	}
}
