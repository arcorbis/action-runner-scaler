package cli

import (
	"context"
	"time"
)

// sleepGap reports the time the wall clock advanced while the monotonic clock did not.
func sleepGap(wall, monotonic time.Duration) time.Duration {
	gap := wall - monotonic
	if gap <= time.Minute {
		return 0
	}
	return gap
}

// watchWake compares elapsed wall and monotonic clocks every 30 seconds.
func watchWake(ctx context.Context, now func() (time.Time, time.Duration), resumed func(time.Duration), tick func()) {
	wall, mono := now()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			nextWall, nextMono := now()
			gap := sleepGap(nextWall.Sub(wall), nextMono-mono)
			wall, mono = nextWall, nextMono
			if gap > 0 {
				resumed(gap)
			}
			tick()
		}
	}
}
