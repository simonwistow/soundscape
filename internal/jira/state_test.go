package jira

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func levels(waiting float64, breached ...string) pollResult {
	r := pollResult{waiting: waiting, breached: map[string]bool{}}
	for _, k := range breached {
		r.breached[k] = true
	}
	return r
}

func TestFirstPollSeedsBreaches(t *testing.T) {
	st := newState()
	st.apply(levels(3, "OPS-1"), t0)
	m := st.snapshot(t0.Add(time.Second), 1)
	if m["sla_breached"] != 0 || m["sla_breached_open"] != 1 || m["requests_waiting"] != 3 {
		t.Errorf("after the seed: %v", m)
	}

	st.apply(levels(5, "OPS-1", "OPS-2"), t0.Add(60*time.Second))
	m = st.snapshot(t0.Add(62*time.Second), 2)
	if m["sla_breached"] != 0.5 {
		t.Errorf("sla_breached = %v, want one new breach over 2s", m["sla_breached"])
	}
	if m["sla_breached_open"] != 2 || m["requests_waiting"] != 5 {
		t.Errorf("levels = %v", m)
	}
	if m := st.snapshot(t0.Add(63*time.Second), 1); m["sla_breached"] != 0 {
		t.Errorf("a breach counted twice: %v", m["sla_breached"])
	}

	// One that's resolved and breaches again counts again.
	st.apply(levels(5, "OPS-2"), t0.Add(120*time.Second))
	st.apply(levels(5, "OPS-1", "OPS-2"), t0.Add(180*time.Second))
	if m := st.snapshot(t0.Add(181*time.Second), 1); m["sla_breached"] != 1 || m["sla_breached_open"] != 2 {
		t.Errorf("a second breach: %v", m)
	}
}

func TestFailedPollHoldsLevels(t *testing.T) {
	st := newState()
	st.apply(levels(4, "OPS-1"), t0)
	st.fail()
	st.fail()
	m := st.snapshot(t0.Add(90*time.Second), 1)
	if m["requests_waiting"] != 4 || m["sla_breached_open"] != 1 {
		t.Errorf("failures lost the levels: %v", m)
	}
	if m["poll_failures"] != 2 || m["stale_s"] != 90 {
		t.Errorf("poll_failures %v, stale_s %v", m["poll_failures"], m["stale_s"])
	}
	st.apply(levels(4), t0.Add(100*time.Second))
	if m := st.snapshot(t0.Add(101*time.Second), 1); m["poll_failures"] != 0 || m["stale_s"] != 1 {
		t.Errorf("a good poll didn't reset the diagnostics: %v", m)
	}
}

// Every rate is on every tick, even at 0, so a mapping always has it.
func TestSnapshotHasEveryRate(t *testing.T) {
	st := newState()
	st.apply(levels(0), t0)
	m := st.snapshot(t0, 1)
	for _, k := range rates {
		if _, ok := m[k]; !ok {
			t.Errorf("snapshot lacks %s", k)
		}
	}
}
