package jira

import (
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// seenFor is how long an event key is remembered. It must be longer
// than maxWindow, so a key is never forgotten while a poll can find its
// event again.
const seenFor = 24 * time.Hour

// Event rates, counted per second between ticks.
var rates = []string{"issues_created", "issues_transitioned", "issues_commented", "issues_resolved", "issues_reopened", "sla_breached", "webhooks_received"}

// Events names the rates whose events are also reported one by one,
// with their times (see source.EventSource).
var Events = []string{"issues_created", "issues_transitioned", "issues_commented", "issues_resolved", "issues_reopened", "sla_breached"}

// state is what polling and webhooks have learnt, behind one mutex.
type state struct {
	mu sync.Mutex
	// waiting is the requests waiting for support at the last good poll.
	waiting float64
	// breached is the open issues past an SLA's goal, by key.
	breached map[string]bool
	// seen dedupes events by key, such as history/123.
	seen map[string]time.Time
	// seedAt is when the first poll began: events before it aren't news.
	seedAt time.Time
	counts *counter
	// pending holds the events since the last tick, each played
	// pollDelay or hookDelay after it happened.
	pending              source.Pending
	pollDelay, hookDelay time.Duration
	lastGood             time.Time
	failures             int
	seeded               bool
}

func newState() *state {
	return &state{
		breached: map[string]bool{},
		seen:     map[string]time.Time{},
		counts:   newCounter(),
	}
}

// apply takes in a good poll. The first one only seeds: what's already
// breached at launch isn't news.
func (st *state) apply(r pollResult, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()

	previous := st.lastGood
	st.waiting = r.waiting
	st.lastGood = now
	st.failures = 0

	if !st.seeded {
		st.seeded = true
		st.seedAt = r.began
		if st.seedAt.IsZero() {
			st.seedAt = now
		}
		st.breached = r.breached
		return
	}
	// A breach has no time of its own: it happened since the last poll.
	fresh := 0
	for k := range r.breached {
		if !st.breached[k] {
			fresh++
		}
	}
	for _, at := range source.Spread(fresh, previous, now) {
		st.counts.add("sla_breached")
		st.pending.Add("sla_breached", at, st.pollDelay)
	}
	st.breached = r.breached

	// Only events since the seed, and inside the longest window a poll
	// looks back, are news; older ones may have been forgotten.
	since := now.Add(-maxWindow * time.Minute)
	if st.seedAt.After(since) {
		since = st.seedAt
	}
	recent := func(v string) bool { return parseTime(v).After(since) }
	polled := func(key, at string, rates ...string) {
		st.count(key, parseTime(at), now, st.pollDelay, rates...)
	}
	for _, i := range r.issues {
		if recent(i.Fields.Created) {
			polled("issue/"+i.ID+"/created", i.Fields.Created, "issues_created")
		}
		for _, h := range i.Changelog.Histories {
			if recent(h.Created) {
				polled("history/"+h.ID, h.Created, changes(h)...)
			}
		}
		for _, c := range i.Fields.Comment.Comments {
			if recent(c.Created) {
				polled("comment/"+c.ID, c.Created, "issues_commented")
			}
		}
	}
	st.prune(now)
}

// count counts the rates for the event with key, which happened at at,
// unless it has been counted already, and notes it to be played delay
// after at. The caller holds mu.
func (st *state) count(key string, at, now time.Time, delay time.Duration, rates ...string) {
	if _, ok := st.seen[key]; ok {
		return
	}
	st.seen[key] = now
	st.happened(at, delay, rates...)
}

// happened counts rates for an event at at, and notes it. The caller
// holds mu.
func (st *state) happened(at time.Time, delay time.Duration, rates ...string) {
	for _, r := range rates {
		st.counts.add(r)
		st.pending.Add(r, at, delay)
	}
}

// takeEvents returns the events since the last call, in the order they
// are due.
func (st *state) takeEvents() []source.Event {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.pending.Take()
}

// event counts a webhook's event, through the same keys as polling, as
// happening when it arrived. An empty key always counts.
func (st *state) event(key string, now time.Time, rates ...string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if key == "" {
		st.happened(now, st.hookDelay, rates...)
		return
	}
	st.count(key, now, now, st.hookDelay, rates...)
}

// received counts an authenticated webhook delivery, and reports
// whether it's new: one whose identifier has been seen is a retry. A
// delivery without an identifier is always new.
func (st *state) received(id string, now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.counts.add("webhooks_received")
	if id == "" {
		return true
	}
	key := "delivery/" + id
	if _, ok := st.seen[key]; ok {
		return false
	}
	st.seen[key] = now
	return true
}

// prune forgets keys older than seenFor. The caller holds mu.
func (st *state) prune(now time.Time) {
	for k, at := range st.seen {
		if now.Sub(at) > seenFor {
			delete(st.seen, k)
		}
	}
}

// changes are the rates a change to an issue counts: a new status is a
// transition, and a resolution set or cleared is a resolution or a
// reopening.
func changes(h history) []string {
	var out []string
	for _, it := range h.Items {
		wasSet, isSet := it.From != "" || it.FromString != "", it.To != "" || it.ToString != ""
		switch {
		case it.Field == "status":
			out = append(out, "issues_transitioned")
		case it.Field == "resolution" && !wasSet && isSet:
			out = append(out, "issues_resolved")
		case it.Field == "resolution" && wasSet && !isSet:
			out = append(out, "issues_reopened")
		}
	}
	return out
}

// lastGoodAt is when the last good poll finished.
func (st *state) lastGoodAt() time.Time {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.lastGood
}

// fail notes a failed poll; the last good levels stay.
func (st *state) fail() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.failures++
}

// snapshot is one tick: the levels, the event rates since the last
// snapshot and the diagnostics.
func (st *state) snapshot(now time.Time, elapsed float64) map[string]float64 {
	st.mu.Lock()
	defer st.mu.Unlock()

	m := st.counts.flush(elapsed)
	m["requests_waiting"] = st.waiting
	m["sla_breached_open"] = float64(len(st.breached))
	m["stale_s"] = max(0, now.Sub(st.lastGood).Seconds())
	m["poll_failures"] = float64(st.failures)
	return m
}

// counter accumulates events between ticks, like betterstack's. state's
// mutex guards it.
type counter struct {
	counts map[string]float64
}

func newCounter() *counter { return &counter{counts: map[string]float64{}} }

func (c *counter) add(name string) { c.counts[name]++ }

// flush returns the counts as per-second rates over elapsed seconds,
// every rate present, and resets them.
func (c *counter) flush(elapsed float64) map[string]float64 {
	if elapsed <= 0 {
		elapsed = 1
	}
	out := make(map[string]float64, len(rates)+4)
	for _, k := range rates {
		out[k] = c.counts[k] / elapsed
	}
	c.counts = map[string]float64{}
	return out
}
