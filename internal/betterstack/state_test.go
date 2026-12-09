package betterstack

import (
	"context"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func TestCountsMonitorAndHeartbeatStatuses(t *testing.T) {
	f, c := newFake(t)
	f.monitors = []string{"up", "up", "down", "validating", "paused", "pending", "maintenance", "mystery"}
	f.heartbeats = []string{"up", "down", "down"}
	r, err := c.poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{
		"monitors_total": 8, "monitors_up": 2, "monitors_down": 1, "monitors_validating": 1,
		"monitors_paused": 1, "monitors_pending": 1, "monitors_maintenance": 1,
		"heartbeats_total": 3, "heartbeats_up": 1, "heartbeats_down": 2, "heartbeats_validating": 0,
		"heartbeats_paused": 0, "heartbeats_pending": 0, "heartbeats_maintenance": 0,
	}
	for k, v := range want {
		if got, ok := r.levels[k]; !ok || got != v {
			t.Errorf("%s = %v (present %v), want %v", k, got, ok, v)
		}
	}
	if len(r.levels) != len(want) {
		t.Errorf("levels = %v", r.levels)
	}
}

func TestIncidentLevelsFromOpenList(t *testing.T) {
	f, c := newFake(t)
	f.open = []fakeIncident{
		{ID: "1", Status: "Started"},
		{ID: "2", Status: "Started"},
		{ID: "3", Status: "Acknowledged", AcknowledgedAt: "2026-12-01T11:00:00Z"},
		{ID: "4", Status: "Validating"},
	}
	r, err := c.poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := newState()
	st.apply(r, t0)
	m := st.snapshot(t0, 1)
	for k, v := range map[string]float64{
		"incidents_open": 4, "incidents_open_unacknowledged": 2,
		"incidents_open_acknowledged": 1, "incidents_open_validating": 1,
	} {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
}

func events(m map[string]float64) map[string]float64 {
	out := map[string]float64{}
	for _, k := range []string{"incidents_started", "incidents_acknowledged", "incidents_resolved", "incidents_reopened"} {
		out[k] = m[k]
	}
	return out
}

func checkEvents(t *testing.T, st *state, when string, want map[string]float64) {
	t.Helper()
	got := events(st.snapshot(t0, 1))
	for k := range got {
		if got[k] != want[k] {
			t.Errorf("%s: %s = %v, want %v (all: %v)", when, k, got[k], want[k], got)
		}
	}
}

func inc(id, status string) incident { return incident{id: id, status: status} }

func result(open []incident, resolved []incident) pollResult {
	r := pollResult{levels: map[string]float64{}, open: map[string]incident{}, resolved: resolved}
	for _, i := range open {
		r.open[i.id] = i
	}
	return r
}

func resolvedAt(id string, at time.Time) incident {
	return incident{id: id, status: "Resolved", resolvedAt: at}
}

func TestFirstPollSeedsWithoutEvents(t *testing.T) {
	st := newState()
	st.apply(result(
		[]incident{inc("1", "Started"), {id: "2", status: "Acknowledged", acknowledgedAt: t0}},
		[]incident{resolvedAt("9", t0.Add(-time.Minute))},
	), t0)
	checkEvents(t, st, "seed", nil)

	// The same picture again is still nothing new.
	st.apply(result(
		[]incident{inc("1", "Started"), {id: "2", status: "Acknowledged", acknowledgedAt: t0}},
		[]incident{resolvedAt("9", t0.Add(-time.Minute))},
	), t0.Add(30*time.Second))
	checkEvents(t, st, "second poll", nil)
}

func TestDiffCountsStartedAcknowledgedResolved(t *testing.T) {
	st := newState()
	st.apply(result(nil, nil), t0)

	st.apply(result([]incident{inc("1", "Started"), inc("2", "Started")}, nil), t0.Add(30*time.Second))
	checkEvents(t, st, "start", map[string]float64{"incidents_started": 2})

	st.apply(result([]incident{{id: "1", status: "Acknowledged", acknowledgedAt: t0}, inc("2", "Started")}, nil), t0.Add(60*time.Second))
	checkEvents(t, st, "ack", map[string]float64{"incidents_acknowledged": 1})

	// Acknowledged again: counted once.
	st.apply(result([]incident{{id: "1", status: "Acknowledged", acknowledgedAt: t0}, inc("2", "Started")}, nil), t0.Add(90*time.Second))
	checkEvents(t, st, "ack again", nil)

	st.apply(result([]incident{inc("2", "Started")}, []incident{resolvedAt("1", t0.Add(100*time.Second))}), t0.Add(120*time.Second))
	checkEvents(t, st, "resolve", map[string]float64{"incidents_resolved": 1})

	st.apply(result([]incident{inc("2", "Started")}, []incident{resolvedAt("1", t0.Add(100*time.Second))}), t0.Add(150*time.Second))
	checkEvents(t, st, "resolved again", nil)
}

func TestDiffCountsQuickIncidentFromResolvedPage(t *testing.T) {
	st := newState()
	st.apply(result(nil, []incident{resolvedAt("old", t0.Add(-time.Hour))}), t0)
	st.apply(result(nil, []incident{resolvedAt("quick", t0.Add(10*time.Second)), resolvedAt("old", t0.Add(-time.Hour))}), t0.Add(30*time.Second))
	checkEvents(t, st, "quick", map[string]float64{"incidents_started": 1, "incidents_resolved": 1})
}

func TestDiffCountsReopened(t *testing.T) {
	st := newState()
	st.apply(result([]incident{inc("1", "Started")}, nil), t0)
	st.apply(result(nil, []incident{resolvedAt("1", t0.Add(10*time.Second))}), t0.Add(30*time.Second))
	checkEvents(t, st, "resolve", map[string]float64{"incidents_resolved": 1})

	st.apply(result([]incident{inc("1", "Started")}, []incident{resolvedAt("1", t0.Add(10*time.Second))}), t0.Add(60*time.Second))
	checkEvents(t, st, "reopen", map[string]float64{"incidents_reopened": 1})

	// Acknowledging and resolving it again count again.
	st.apply(result([]incident{{id: "1", status: "Acknowledged", acknowledgedAt: t0.Add(70 * time.Second)}}, nil), t0.Add(90*time.Second))
	checkEvents(t, st, "re-ack", map[string]float64{"incidents_acknowledged": 1})
	st.apply(result(nil, []incident{resolvedAt("1", t0.Add(100*time.Second))}), t0.Add(120*time.Second))
	checkEvents(t, st, "re-resolve", map[string]float64{"incidents_resolved": 1})
}

func TestDroppedIncidentWithoutResolutionCountsNothing(t *testing.T) {
	st := newState()
	st.apply(result([]incident{inc("1", "Started"), inc("2", "Started")}, nil), t0)
	st.apply(result([]incident{inc("2", "Started")}, nil), t0.Add(30*time.Second))
	checkEvents(t, st, "drop", nil)
	if m := st.snapshot(t0.Add(30*time.Second), 1); m["incidents_open"] != 1 {
		t.Errorf("incidents_open = %v, want 1", m["incidents_open"])
	}
}

func TestSeenPrunedAfter24h(t *testing.T) {
	st := newState()
	st.mark("1", "resolved", t0)
	st.mark("2", "started", t0.Add(2*time.Hour))
	st.prune(t0.Add(24*time.Hour + time.Second))
	if _, ok := st.seen["1/resolved"]; ok {
		t.Error("a day-old key survived")
	}
	if _, ok := st.seen["2/started"]; !ok {
		t.Error("a 22-hour-old key was pruned")
	}

	// A key for an incident still open is kept, so it isn't counted
	// again when it resolves.
	st = newState()
	st.apply(result(nil, nil), t0)
	st.apply(result([]incident{inc("long", "Started")}, nil), t0.Add(time.Minute))
	checkEvents(t, st, "start", map[string]float64{"incidents_started": 1})
	st.apply(result([]incident{inc("long", "Started")}, nil), t0.Add(30*time.Hour))
	st.apply(result(nil, []incident{resolvedAt("long", t0.Add(31*time.Hour))}), t0.Add(31*time.Hour))
	checkEvents(t, st, "late resolve", map[string]float64{"incidents_resolved": 1})
}

func TestFailuresKeepLevelsAndGrowStaleness(t *testing.T) {
	st := newState()
	r := result(nil, nil)
	r.levels["monitors_up"] = 7
	st.apply(r, t0)
	st.fail()
	st.fail()
	m := st.snapshot(t0.Add(90*time.Second), 1)
	if m["monitors_up"] != 7 || m["poll_failures"] != 2 || m["stale_s"] != 90 {
		t.Errorf("after failures: %v", m)
	}
	st.apply(r, t0.Add(100*time.Second))
	if m := st.snapshot(t0.Add(100*time.Second), 1); m["poll_failures"] != 0 || m["stale_s"] != 0 {
		t.Errorf("after recovery: %v", m)
	}
}

// An incident can resolve between a poll's open-list call and its
// resolved-list call, so it shows in both. It counts as started then,
// and as resolved on the next poll, even though its resolved_at is no
// newer than what that poll already saw, or than a later resolution.
func TestResolvedBetweenAPollsTwoCallsCounts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other []incident
	}{
		{"alone", nil},
		{"with a later resolution", []incident{resolvedAt("44", t0.Add(28*time.Second))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newState()
			st.apply(result(nil, nil), t0)

			r := result([]incident{inc("42", "Started")}, append([]incident{resolvedAt("42", t0.Add(25*time.Second))}, tc.other...))
			r.began = t0.Add(20 * time.Second)
			st.apply(r, t0.Add(30*time.Second))
			want := map[string]float64{"incidents_started": 1 + float64(len(tc.other))}
			if tc.other != nil {
				want["incidents_resolved"] = 1
			}
			checkEvents(t, st, "poll 2", want)

			r = result(nil, append([]incident{resolvedAt("42", t0.Add(25*time.Second))}, tc.other...))
			r.began = t0.Add(50 * time.Second)
			st.apply(r, t0.Add(60*time.Second))
			checkEvents(t, st, "poll 3", map[string]float64{"incidents_resolved": 1})
			if m := st.snapshot(t0.Add(60*time.Second), 1); m["incidents_open"] != 0 {
				t.Errorf("incidents_open = %v, want 0", m["incidents_open"])
			}

			st.apply(r, t0.Add(90*time.Second))
			checkEvents(t, st, "poll 4", nil)
		})
	}
}
