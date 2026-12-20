package cli

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestSleepGap(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		wall, monotonic, want time.Duration
	}{
		{"sleep", 11*time.Minute + 30*time.Second, 30 * time.Second, 11 * time.Minute},
		{"normal", 30 * time.Second, 30 * time.Second, 0},
		{"threshold", 90 * time.Second, 30 * time.Second, 0},
		{"backward clock", -time.Minute, 30 * time.Second, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sleepGap(tc.wall, tc.monotonic); got != tc.want {
				t.Errorf("sleepGap = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWatchWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		reads := 0
		now := func() (time.Time, time.Duration) {
			reads++
			if reads == 1 {
				return time.Unix(0, 0), 0
			}
			return time.Unix(690, 0), 30 * time.Second
		}
		resumed := make(chan time.Duration, 1)
		go watchWake(ctx, now, func(d time.Duration) { resumed <- d }, func() {})
		synctest.Wait()
		time.Sleep(30 * time.Second)
		synctest.Wait()
		select {
		case got := <-resumed:
			if got != 11*time.Minute {
				t.Fatalf("sleep = %v, want 11m", got)
			}
		default:
			t.Fatal("no wake reported")
		}
	})
}
