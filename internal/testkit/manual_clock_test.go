package testkit

import (
	"testing"
	"time"
)

func TestManualClockAdvance(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 8, 30, 0, 0, 0, 0, time.UTC)
	clock := NewManualClock(start)
	clock.Advance(5 * time.Minute)
	if got := clock.Now(); !got.Equal(start.Add(5 * time.Minute)) {
		t.Fatalf("Now() = %s", got)
	}
}
