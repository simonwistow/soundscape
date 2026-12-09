package betterstack

import (
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// The source polls, so a run can tell when its data has gone stale: its
// stale_s is the time since its last good poll.
func TestSourceIsPolled(t *testing.T) {
	var src source.Source = &Source{Interval: 45 * time.Second}
	p, ok := src.(source.Polled)
	if !ok {
		t.Fatal("Source isn't a source.Polled")
	}
	if got := p.PollInterval(); got != 45*time.Second {
		t.Errorf("PollInterval = %v, want 45s", got)
	}
	age, ok := p.PollAge(map[string]float64{"stale_s": 12.5})
	if !ok || age != 12500*time.Millisecond {
		t.Errorf("PollAge = %v, %v; want 12.5s, true", age, ok)
	}
	if _, ok := p.PollAge(map[string]float64{}); ok {
		t.Error("PollAge found an age in a tick without stale_s")
	}
}

// PollInterval is the interval the source really polls at, which is
// never under minInterval.
func TestPollIntervalHasAFloor(t *testing.T) {
	if got := (&Source{}).PollInterval(); got != minInterval {
		t.Errorf("PollInterval with no Interval = %v, want %v", got, minInterval)
	}
}
