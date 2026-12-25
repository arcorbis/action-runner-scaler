package logging_test

import (
	"io"
	"strings"
	"testing"

	"github.com/arcorbis/action-runner-scaler/internal/logging"
)

func TestRunnerExitCauseFromTheOutputTail(t *testing.T) {
	for _, test := range []struct {
		output string
		want   logging.ExitCause
	}{
		{"Connection REFUSED", logging.ExitConnectionRefused},
		{"token not yet valid", logging.ExitClockSkew},
		{"network is unreachable", logging.ExitNetwork},
		{"registration token has expired", logging.ExitRegistrationExpired},
		{`Error: getting container from store "781163720c85": container not known`, logging.ExitContainerNotKnown},
		{"newuidmap: write to uid_map failed: Operation not permitted", logging.ExitUserNamespace},
		{"newgidmap: write to gid_map failed: Operation not permitted", logging.ExitUserNamespace},
		{"Error: cannot set up namespace: exit status 1", logging.ExitUserNamespace},
		{"unrecognized failure", logging.ExitUnknown},
		{"connection refused" + strings.Repeat("x", 4096), logging.ExitUnknown},
		{strings.Repeat("x", 4096) + "connection refused", logging.ExitConnectionRefused},
	} {
		var output logging.ExitOutput
		half := len(test.output) / 2
		_, _ = io.WriteString(&output, test.output[:half])
		_, _ = io.WriteString(&output, test.output[half:])
		if got := output.Cause(); got != test.want {
			t.Errorf("cause = %q, want %q", got, test.want)
		}
		if got := output.Cause(); got != logging.ExitUnknown {
			t.Errorf("cause after clearing the output = %q, want unknown", got)
		}
	}
}
