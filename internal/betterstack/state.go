package betterstack

import (
	"strings"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// seenFor is how long an event key is remembered.
const seenFor = 24 * time.Hour

// Event rates, counted per second between ticks.
var rates = []string{"incidents_started", "incidents_acknowledged", "incidents_resolved", "incidents_reopened", "webhooks_received"}

// Events names the rates whose events are also reported one by one,
// with their times (see source.EventSource).
var Events = []string{"incidents_started", "incidents_acknowledged", "incidents_resolved", "incidents_reopened"}

// state is what polling and webhooks have learnt, behind one mutex.
type state struct {
	mu sync.Mutex
	// levels are the monitor and heartbeat counts from the last good poll.
	levels map[string]float64
	// open is the open incidents' statuses, by id.
	open map[string]string
	// seen dedupes events, keyed id/kind.
	seen              map[string]time.Time
	resolvedWatermark time.Time
	counts            *counter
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
		levels: map[string]float64{},
		open:   map[string]string{},
		seen:   map[string]time.Time{},
		counts: newCounter(),
	}
}

func key(id, kind string) string { return id + "/" + kind }

// mark records an event key; the caller holds mu, or owns st.
func (st *state) mark(id, kind string, now time.Time) { st.seen[key(id, kind)] = now }

func (st *state) has(id, kind string) bool {
	_, ok := st.seen[key(id, kind)]
	return ok
}

// prune forgets keys older than a day, except those of incidents still
// open, which would otherwise count again when they resolve.
func (st *state) prune(now time.Time) {
	for k, at := range st.seen {
		id := k[:strings.LastIndex(k, "/")]
		if _, open := st.open[id]; open {
			continue
		}
		if now.Sub(at) > seenFor {
			delete(st.seen, k)
		}
	}
}

// apply takes in a good poll. The first one only seeds: what's already
// open or resolved at launch isn't news.
func (st *state) apply(r pollResult, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()

	// An event the API gives no time for happened since the last poll:
	// it's placed in the middle.
	previous := st.lastGood
	when := func(t time.Time) time.Time {
		if t.IsZero() {
			return source.Spread(1, previous, now)[0]
		}
		return t
	}
	st.levels = r.levels
	st.lastGood = now
	st.failures = 0

	watermark := st.resolvedWatermark
	for _, i := range r.resolved {
		if i.resolvedAt.After(watermark) {
			watermark = i.resolvedAt
		}
	}

	if !st.seeded {
		st.seeded = true
		for id, i := range r.open {
			st.mark(id, "started", now)
			if acknowledged(i) {
				st.mark(id, "acknowledged", now)
			}
		}
		for _, i := range r.resolved {
			st.mark(i.id, "resolved", now)
		}
		st.open = statusesOf(r.open)
		st.resolvedWatermark = watermark
		return
	}

	// A webhook can land while a poll is in flight. What it marked since
	// the poll began is newer than the poll, so the poll doesn't undo it.
	newer := func(id, kind string) bool {
		at, ok := st.seen[key(id, kind)]
		return ok && !r.began.IsZero() && !at.Before(r.began)
	}

	was := st.open
	next := statusesOf(r.open)
	for id, i := range r.open {
		if _, ok := was[id]; !ok {
			if newer(id, "resolved") {
				delete(next, id)
				continue
			}
			st.opened(id, now, when(i.startedAt), st.pollDelay, false)
		}
		if prev, ok := was[id]; ok && newer(id, "acknowledged") && !acknowledged(i) {
			next[id] = prev
		}
		if acknowledged(i) && !st.has(id, "acknowledged") {
			st.happened("incidents_acknowledged", when(i.acknowledgedAt), st.pollDelay)
			st.mark(id, "acknowledged", now)
		}
	}

	for _, i := range r.resolved {
		if _, stillOpen := r.open[i.id]; stillOpen {
			continue
		}
		// The watermark only screens out old resolutions of incidents not
		// known to be open. One open at the last poll that has gone from
		// the open list is news whenever it resolved: it may have
		// resolved between that poll's two incident calls, behind the
		// watermark that poll set.
		_, wasOpen := was[i.id]
		if (!wasOpen && !i.resolvedAt.After(st.resolvedWatermark)) || st.has(i.id, "resolved") {
			continue
		}
		// Started and resolved between two polls.
		if !wasOpen && !st.has(i.id, "started") && !st.has(i.id, "reopened") {
			st.happened("incidents_started", when(i.startedAt), st.pollDelay)
			st.mark(i.id, "started", now)
		}
		st.happened("incidents_resolved", when(i.resolvedAt), st.pollDelay)
		st.mark(i.id, "resolved", now)
	}
	st.resolvedWatermark = watermark

	// What dropped out of the open list without resolving was probably
	// deleted or unshared: it simply goes, unless a webhook opened it
	// after the poll began.
	for id, status := range was {
		if _, ok := next[id]; !ok && (newer(id, "started") || newer(id, "reopened")) {
			next[id] = status
		}
	}
	st.open = next
	st.prune(now)
}

// opened counts an incident that is open, unless it has been counted
// already: as reopened if it had resolved, otherwise as started, or as
// reopened when reopen is set. It happened at at, to be played delay
// later. It reports whether it counted. The caller holds mu.
func (st *state) opened(id string, now, at time.Time, delay time.Duration, reopen bool) bool {
	switch {
	case st.has(id, "resolved"):
		delete(st.seen, key(id, "resolved"))
		delete(st.seen, key(id, "acknowledged"))
	case st.has(id, "started") || st.has(id, "reopened"):
		return false
	case !reopen:
		st.happened("incidents_started", at, delay)
		st.mark(id, "started", now)
		return true
	}
	st.happened("incidents_reopened", at, delay)
	st.mark(id, "reopened", now)
	return true
}

// happened counts an event at at, and notes it. The caller holds mu.
func (st *state) happened(rate string, at time.Time, delay time.Duration) {
	st.counts.add(rate)
	st.pending.Add(rate, at, delay)
}

// takeEvents returns the events since the last call, in the order they
// are due.
func (st *state) takeEvents() []source.Event {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.pending.Take()
}

// received counts an authenticated webhook delivery, used or not.
func (st *state) received() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.counts.add("webhooks_received")
}

// webhook takes in one incident event: started, acknowledged, resolved
// or reopened. It counts the event through the same keys as polling, so
// an event is counted once whichever sees it first, and it updates the
// open incidents straight away. The next poll replaces them.
func (st *state) webhook(event, id string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()

	_, isOpen := st.open[id]
	switch event {
	case "started", "reopened":
		// A repeated or late delivery leaves the status as it is.
		if st.opened(id, now, now, st.hookDelay, event == "reopened") || !isOpen {
			st.open[id] = "Started"
		}
	case "acknowledged":
		if !isOpen && !st.has(id, "resolved") {
			st.opened(id, now, now, st.hookDelay, false)
			isOpen = true
		}
		if isOpen {
			st.open[id] = "Acknowledged"
		}
		if !st.has(id, "acknowledged") {
			st.happened("incidents_acknowledged", now, st.hookDelay)
			st.mark(id, "acknowledged", now)
		}
	case "resolved":
		if !st.has(id, "resolved") {
			if !isOpen && !st.has(id, "started") && !st.has(id, "reopened") {
				st.happened("incidents_started", now, st.hookDelay)
				st.mark(id, "started", now)
			}
			st.happened("incidents_resolved", now, st.hookDelay)
			st.mark(id, "resolved", now)
		}
		delete(st.open, id)
	}
}

func acknowledged(i incident) bool {
	return i.status == "Acknowledged" || !i.acknowledgedAt.IsZero()
}

func statusesOf(open map[string]incident) map[string]string {
	out := make(map[string]string, len(open))
	for id, i := range open {
		out[id] = i.status
	}
	return out
}

// fail notes a failed poll; the last good levels stay.
func (st *state) fail() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.failures++
}

// snapshot is one tick: the levels, the open incidents, the event rates
// since the last snapshot and the diagnostics.
func (st *state) snapshot(now time.Time, elapsed float64) map[string]float64 {
	st.mu.Lock()
	defer st.mu.Unlock()

	m := make(map[string]float64, len(st.levels)+16)
	for k, v := range st.levels {
		m[k] = v
	}
	m["incidents_open"] = float64(len(st.open))
	m["incidents_open_unacknowledged"] = 0
	m["incidents_open_acknowledged"] = 0
	m["incidents_open_validating"] = 0
	for _, status := range st.open {
		switch status {
		case "Started":
			m["incidents_open_unacknowledged"]++
		case "Acknowledged":
			m["incidents_open_acknowledged"]++
		case "Validating":
			m["incidents_open_validating"]++
		}
	}
	for k, v := range st.counts.flush(elapsed) {
		m[k] = v
	}
	m["stale_s"] = max(0, now.Sub(st.lastGood).Seconds())
	m["poll_failures"] = float64(st.failures)
	return m
}

// counter accumulates events between ticks, like wikipedia's. state's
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
	out := make(map[string]float64, len(rates))
	for _, k := range rates {
		out[k] = c.counts[k] / elapsed
	}
	c.counts = map[string]float64{}
	return out
}
