package github

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// seenFor is how long an event key is remembered.
const seenFor = 24 * time.Hour

// Event rates, counted per second between ticks.
var rates = []string{"runs_succeeded", "runs_failed", "jobs_started", "jobs_failed", "webhooks_received"}

// Events names the rates whose events are also reported one by one,
// with their times (see source.EventSource).
var Events = []string{"runs_succeeded", "runs_failed", "jobs_started", "jobs_failed"}

// state is what polling and webhooks have learnt, behind one mutex.
type state struct {
	mu sync.Mutex
	// watched is each watched repo's branch, by lower-case full name.
	watched map[string]string
	// active is the runs queued or in progress, by id, and touched when
	// a webhook last changed one.
	active  map[int64]string
	touched map[int64]time.Time
	// workflows is each workflow on a watched branch, by workflowKey.
	workflows map[string]workflow
	// seen dedupes events, such as a run's attempt finishing, and
	// webhook deliveries.
	seen   map[string]time.Time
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
		watched:   map[string]string{},
		active:    map[int64]string{},
		touched:   map[int64]time.Time{},
		workflows: map[string]workflow{},
		seen:      map[string]time.Time{},
		counts:    newCounter(),
	}
}

// runKey names one attempt of a run: a re-run is a new attempt.
func runKey(id int64, attempt int) string {
	return "run/" + strconv.FormatInt(id, 10) + "/" + strconv.Itoa(max(attempt, 1))
}

// apply takes in a good poll. The first one only seeds: runs already
// finished at launch aren't news.
func (st *state) apply(r pollResult, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()

	// A webhook can land while a poll is in flight. What it changed
	// since the poll began is newer than the poll, so the poll doesn't
	// undo it.
	newer := func(at time.Time) bool { return !r.began.IsZero() && !at.IsZero() && !at.Before(r.began) }
	for id, at := range st.touched {
		if !newer(at) {
			delete(st.touched, id)
			continue
		}
		if status, ok := st.active[id]; ok {
			r.active[id] = status
		} else {
			delete(r.active, id)
		}
	}
	for k, w := range st.workflows {
		if newer(w.touched) {
			r.workflows[k] = w
		}
	}
	st.active = r.active
	st.workflows = r.workflows
	st.lastGood = now
	st.failures = 0

	for _, run := range r.completed {
		k := runKey(run.ID, run.RunAttempt)
		_, ok := st.seen[k]
		// Still on the page: remember it for another day.
		st.seen[k] = now
		if !ok && st.seeded {
			at := run.UpdatedAt
			if at.IsZero() {
				at = now
			}
			st.completed(run.Conclusion, at, st.pollDelay)
		}
	}
	st.seeded = true
	st.prune(now)
}

// completed counts a run that finished at at, to be played delay after
// it. The caller holds mu.
func (st *state) completed(conclusion string, at time.Time, delay time.Duration) {
	switch {
	case passed(conclusion):
		st.happened("runs_succeeded", at, delay)
	case failed(conclusion):
		st.happened("runs_failed", at, delay)
	}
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

// prune forgets keys not seen for a day. A run still on the newest page
// is seen again by every poll, so it isn't forgotten and counted again.
func (st *state) prune(now time.Time) {
	for k, at := range st.seen {
		if now.Sub(at) > seenFor {
			delete(st.seen, k)
		}
	}
}

// watch sets the repos webhooks count for, with their branches.
func (st *state) watch(repos []Repo) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, r := range repos {
		st.watched[strings.ToLower(r.FullName())] = r.Branch
	}
}

func (st *state) watching(repo string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, ok := st.watched[strings.ToLower(repo)]
	return ok
}

// received counts a signed webhook delivery, used or not.
func (st *state) received() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.counts.add("webhooks_received")
}

// delivery reports whether a delivery is new, and remembers it. GitHub
// sends a redelivery with the same ID.
func (st *state) delivery(id string, now time.Time) bool {
	if id == "" {
		return true
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.first("delivery/"+id, now)
}

// first reports whether an event key is new, and remembers it. The
// caller holds mu.
func (st *state) first(k string, now time.Time) bool {
	if _, ok := st.seen[k]; ok {
		return false
	}
	st.seen[k] = now
	return true
}

// workflowRun takes in a workflow_run webhook for a watched repo. It
// moves the run between queued, in progress and finished at once, and
// counts its finish through the same keys as polling, so it counts
// once whichever sees it first. A finish on the watched branch turns it
// red or green, unless a newer run has already decided.
func (st *state) workflowRun(action, repo string, r run, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()

	k := runKey(r.ID, r.RunAttempt)
	switch action {
	case "requested", "in_progress":
		if _, finished := st.seen[k]; finished {
			return
		}
		switch {
		case queued[r.Status]:
			st.active[r.ID] = "queued"
		case r.Status == "in_progress":
			st.active[r.ID] = "in_progress"
		default:
			return
		}
		st.touched[r.ID] = now
	case "completed":
		delete(st.active, r.ID)
		st.touched[r.ID] = now
		if st.first(k, now) {
			st.completed(r.Conclusion, now, st.hookDelay)
		}
		repo = strings.ToLower(repo)
		if r.HeadBranch != st.watched[repo] || !r.builds(repo) || (!passed(r.Conclusion) && !failed(r.Conclusion)) {
			return
		}
		key := workflowKey(repo, r.WorkflowID)
		w := st.workflows[key]
		if r.CreatedAt.Before(w.latest) {
			return
		}
		switch {
		case passed(r.Conclusion):
			w.red, w.since = false, time.Time{}
		case !w.red:
			w.red, w.since = true, r.CreatedAt
		}
		w.repo, w.latest, w.touched = repo, r.CreatedAt, now
		st.workflows[key] = w
	}
}

// job takes in a workflow_job webhook for a watched repo: a job that
// started, or one that finished and failed. Each counts once.
func (st *state) job(action string, id int64, attempt int, conclusion string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	k := "job/" + strconv.FormatInt(id, 10) + "/" + strconv.Itoa(max(attempt, 1))
	switch {
	case action == "in_progress" && st.first(k+"/started", now):
		st.happened("jobs_started", now, st.hookDelay)
	case action == "completed" && failed(conclusion) && st.first(k+"/failed", now):
		st.happened("jobs_failed", now, st.hookDelay)
	}
}

// suite takes in another CI app's check suite finishing, counting it as
// a run. A suite run again finishes with a new updated time.
func (st *state) suite(id int64, updated, conclusion string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.first("suite/"+strconv.FormatInt(id, 10)+"/"+updated, now) {
		st.completed(conclusion, now, st.hookDelay)
	}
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

	m := map[string]float64{"runs_queued": 0, "runs_in_progress": 0}
	for _, status := range st.active {
		if status == "queued" {
			m["runs_queued"]++
		} else {
			m["runs_in_progress"]++
		}
	}
	red := map[string]bool{}
	var longest time.Duration
	for _, w := range st.workflows {
		if w.red {
			red[w.repo] = true
			longest = max(longest, now.Sub(w.since))
		}
	}
	m["branches_red"] = float64(len(red))
	m["red_for_s"] = longest.Seconds()
	for k, v := range st.counts.flush(elapsed) {
		m[k] = v
	}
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
	out := make(map[string]float64, len(rates))
	for _, k := range rates {
		out[k] = c.counts[k] / elapsed
	}
	c.counts = map[string]float64{}
	return out
}
