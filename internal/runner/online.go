package runner

import (
	"bytes"
	"io"
	"time"
)

const (
	listenerTime   = "2006-01-02 15:04:05Z"
	listenerMarker = ": Listening for Jobs"
)

// ObserveOnline detects the Runner.Listener line printed after GitHub accepts a session.
// It invokes online once and passes all output to diagnostics.
func ObserveOnline(diagnostics io.Writer, online func()) io.Writer {
	if online == nil {
		return diagnostics
	}
	return &onlineOutput{diagnostics: diagnostics, online: online}
}

type onlineOutput struct {
	diagnostics io.Writer
	online      func()
	prefix      [len(listenerTime) + len(listenerMarker) + 1]byte
	size        int
	overlong    bool
}

func (o *onlineOutput) Write(p []byte) (int, error) {
	n, err := o.diagnostics.Write(p)
	for p = p[:n]; o.online != nil && len(p) > 0; {
		line, rest, complete := bytes.Cut(p, []byte{'\n'})
		if len(line) > len(o.prefix)-o.size {
			o.overlong = true
		} else if !o.overlong {
			o.size += copy(o.prefix[o.size:], line)
		}
		if !complete {
			break
		}
		text := bytes.TrimSuffix(o.prefix[:o.size], []byte{'\r'})
		if !o.overlong && len(text) == len(listenerTime)+len(listenerMarker) &&
			string(text[len(listenerTime):]) == listenerMarker {
			if _, err := time.Parse(listenerTime, string(text[:len(listenerTime)])); err == nil {
				o.online()
				o.online = nil
			}
		}
		clear(o.prefix[:o.size])
		o.size, o.overlong = 0, false
		p = rest
	}
	return n, err
}
