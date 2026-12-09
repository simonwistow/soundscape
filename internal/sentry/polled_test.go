package sentry

import (
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// Sentry's stale_s follows its data's newest complete bucket, which lags
// by a minute or more even when every poll succeeds, so poll_age_s, the
// time since the last good poll, is what says whether its data has gone
// stale.
func TestSourceIsPolled(t *testing.T) {
	var src source.Source = &Source{Interval: 30 * time.Second}
	p, ok := src.(source.Polled)
	if !ok {
		t.Fatal("Source isn't a source.Polled")
	}
	if got := p.PollInterval(); got != 30*time.Second {
		t.Errorf("PollInterval = %v, want 30s", got)
	}
	age, ok := p.PollAge(map[string]float64{"poll_age_s": 7, "stale_s": 95})
	if !ok || age != 7*time.Second {
		t.Errorf("PollAge = %v, %v; want 7s, true", age, ok)
	}
}

func TestMetricsGivePollAge(t *testing.T) {
	st := newState(false)
	now := time.Unix(10_000, 0)
	if _, ok := st.metrics(now)["poll_age_s"]; ok {
		t.Fatal("poll_age_s before any good poll")
	}
	st.polled(now)
	if got := st.metrics(now.Add(42 * time.Second))["poll_age_s"]; got != 42 {
		t.Fatalf("poll_age_s = %v 42s after a good poll, want 42", got)
	}
}

// PollInterval is the interval the source really polls at, which is
// never under minInterval.
func TestPollIntervalHasAFloor(t *testing.T) {
	if got := (&Source{}).PollInterval(); got != minInterval {
		t.Errorf("PollInterval with no Interval = %v, want %v", got, minInterval)
	}
}
