package scaler_test

import (
	"github.com/arcorbis/action-runner-scaler/internal/runner"
	"github.com/arcorbis/action-runner-scaler/internal/scaler"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunnerReadiness(t *testing.T) {
	for _, c := range []struct {
		name               string
		readyAt            time.Duration
		exitBeforeDeadline bool
	}{
		{"online before the deadline", 20 * time.Second, false},
		{"offline then online", 3 * time.Minute, false},
		{"exit before the deadline", 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t, 1)
				r.startRunners(t, 1)
				req := r.runtime.Requests()[0]
				ready := func() {
					req.Online()
					req.Online()
					synctest.Wait()
				}
				time.Sleep(20 * time.Second)
				synctest.Wait()
				if events := r.logs.Events("runner.offline"); len(events) != 0 {
					t.Fatalf("warned before the deadline: %v", events)
				}
				if c.exitBeforeDeadline {
					r.runtime.Exit(0)
				}
				if c.readyAt == 20*time.Second {
					ready()
				}
				time.Sleep(100 * time.Second)
				synctest.Wait()
				if c.readyAt > 2*time.Minute {
					offline := onlyEvent(t, r.logs, "runner.offline")
					checkAttributes(t, offline, map[string]any{"runner.class": "small", "runner.offline.duration": 120.0})
					time.Sleep(c.readyAt - 2*time.Minute)
					ready()
				} else if events := r.logs.Events("runner.offline"); len(events) != 0 {
					t.Fatalf("unexpected offline events: %v", events)
				}
				if !c.exitBeforeDeadline {
					record := onlyEvent(t, r.logs, "runner.online")
					checkAttributes(t, record, map[string]any{"runner.class": "small", "runner.online.duration": c.readyAt.Seconds()})
					r.runtime.Exit(0)
				}
				time.Sleep(4 * time.Minute)
				synctest.Wait()
				if len(r.logs.Events("runner.offline")) > 1 {
					t.Error("warned more than once")
				}
				r.logs.CheckAll(t, req.Name, testHost)
			})
		})
	}
}

func TestOnlineCallbackUsesTimeBeforeRuntimeRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, 1)
		var launch time.Time
		r.config.Online = func(started time.Time) { launch = started }
		var err error
		r.scaler, err = scaler.New(r.config)
		if err != nil {
			t.Fatal(err)
		}
		r.runtime.OnRun = func(runner.Request) { time.Sleep(time.Second) }
		before := time.Now()
		r.startRunners(t, 1)
		r.runtime.Requests()[0].Online()
		synctest.Wait()
		if launch.IsZero() || launch.After(before) {
			t.Fatalf("launch %v, before %v", launch, before)
		}
	})
}
