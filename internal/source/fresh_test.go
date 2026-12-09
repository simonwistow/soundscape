package source

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"
)

// fakePolled is a polled source driven by hand: each call to tick emits
// one tick whose age is how long ago its last good poll was.
type fakePolled struct {
	interval time.Duration
	emit     Emit
	events   EmitEvent
	ready    chan struct{}
}

func newFakePolled(interval time.Duration) *fakePolled {
	return &fakePolled{interval: interval, ready: make(chan struct{})}
}

func (f *fakePolled) Run(ctx context.Context, emit Emit) error {
	f.emit = emit
	close(f.ready)
	<-ctx.Done()
	return ctx.Err()
}

func (f *fakePolled) Events(e EmitEvent) { f.events = e }

func (f *fakePolled) PollInterval() time.Duration { return f.interval }

func (f *fakePolled) PollAge(m map[string]float64) (time.Duration, bool) {
	v, ok := m["stale_s"]
	return time.Duration(v * float64(time.Second)), ok
}

// watchRun runs a watched fake and collects its ticks and events.
type watchRun struct {
	fake   *fakePolled
	ticks  []map[string]float64
	events []Event
	logs   *bytes.Buffer
	cancel func()
}

func newWatchRun(t *testing.T, staleAfter time.Duration, eventMetrics ...string) *watchRun {
	t.Helper()
	r := &watchRun{fake: newFakePolled(30 * time.Second), logs: &bytes.Buffer{}}
	log.SetOutput(r.logs)
	t.Cleanup(func() { log.SetOutput(nil) })
	w := Watch("jira", r.fake, staleAfter, eventMetrics)
	es, ok := w.(EventSource)
	if !ok {
		t.Fatal("a watched event source isn't an EventSource")
	}
	es.Events(func(ev Event) { r.events = append(r.events, ev) })
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	t.Cleanup(cancel)
	go func() { _ = w.Run(ctx, func(_ int64, m map[string]float64) { r.ticks = append(r.ticks, m) }) }()
	<-r.fake.ready
	return r
}

// tick emits one tick from the source, with its last good poll age seconds
// ago and the given extra metrics.
func (r *watchRun) tick(age float64, extra map[string]float64) map[string]float64 {
	m := map[string]float64{"stale_s": age}
	for k, v := range extra {
		m[k] = v
	}
	r.fake.emit(1000, m)
	return r.ticks[len(r.ticks)-1]
}

func TestWatchMarksFreshTicks(t *testing.T) {
	r := newWatchRun(t, 90*time.Second)
	if got := r.tick(10, nil)[FreshMetric]; got != 1 {
		t.Fatalf("fresh = %v with a poll 10s ago, want 1", got)
	}
	if got := r.tick(90, nil)[FreshMetric]; got != 1 {
		t.Fatalf("fresh = %v at exactly stale_after, want 1", got)
	}
}

func TestWatchMarksStaleTicksAndLogs(t *testing.T) {
	r := newWatchRun(t, 90*time.Second)
	r.tick(10, nil)
	if got := r.tick(91, nil)[FreshMetric]; got != 0 {
		t.Fatalf("fresh = %v with a poll 91s ago, want 0", got)
	}
	r.tick(120, nil)
	if n := strings.Count(r.logs.String(), "jira is stale"); n != 1 {
		t.Fatalf("logged %d stale lines, want 1:\n%s", n, r.logs)
	}
}

func TestWatchRecovers(t *testing.T) {
	r := newWatchRun(t, 90*time.Second)
	r.tick(200, nil)
	if got := r.tick(1, nil)[FreshMetric]; got != 1 {
		t.Fatalf("fresh = %v after a good poll, want 1", got)
	}
	if !strings.Contains(r.logs.String(), "jira is back") {
		t.Fatalf("no line saying the source is back:\n%s", r.logs)
	}
}

func TestWatchZeroesEventRatesWhileStale(t *testing.T) {
	r := newWatchRun(t, 90*time.Second, "issues_created")
	got := r.tick(200, map[string]float64{"issues_created": 0.5, "requests_waiting": 3})
	if got["issues_created"] != 0 {
		t.Errorf("issues_created = %v while stale, want 0", got["issues_created"])
	}
	if got["requests_waiting"] != 3 {
		t.Errorf("requests_waiting = %v while stale, want the held 3", got["requests_waiting"])
	}
	got = r.tick(5, map[string]float64{"issues_created": 0.5})
	if got["issues_created"] != 0.5 {
		t.Errorf("issues_created = %v once fresh, want 0.5", got["issues_created"])
	}
}

func TestWatchDropsEventsWhileStale(t *testing.T) {
	r := newWatchRun(t, 90*time.Second)
	at := time.Unix(1000, 0)
	r.tick(5, nil)
	r.fake.events(Event{Metric: "issues_created", At: at})
	r.tick(200, nil)
	r.fake.events(Event{Metric: "issues_created", At: at})
	r.tick(5, nil)
	r.fake.events(Event{Metric: "issues_created", At: at})
	if len(r.events) != 2 {
		t.Fatalf("passed on %d events, want 2 (none while stale)", len(r.events))
	}
}

func TestWatchDefaultsToThreePolls(t *testing.T) {
	r := newWatchRun(t, 0)
	if got := r.tick(89, nil)[FreshMetric]; got != 1 {
		t.Fatalf("fresh = %v 89s after a poll every 30s, want 1", got)
	}
	if got := r.tick(91, nil)[FreshMetric]; got != 0 {
		t.Fatalf("fresh = %v 91s after a poll every 30s, want 0", got)
	}
}

func TestWatchLeavesUnpolledSourcesAlone(t *testing.T) {
	sim := &Simulation{}
	if got := Watch("simulate", sim, 0, nil); got != Source(sim) {
		t.Fatalf("Watch wrapped a source that doesn't poll: %T", got)
	}
}

func TestStaleAfterIsACommonOption(t *testing.T) {
	named, err := ParseSpecs([]string{"simulate:stale_after=5m"})
	if err != nil {
		t.Fatal(err)
	}
	if named[0].StaleAfter != 5*time.Minute {
		t.Fatalf("StaleAfter = %v, want 5m", named[0].StaleAfter)
	}
	if len(named[0].Spec.Options) != 0 {
		t.Fatalf("stale_after left in the spec: %v", named[0].Spec.Options)
	}
	for _, bad := range []string{"simulate:stale_after=soon", "simulate:stale_after=0s", "simulate:stale_after=-1m"} {
		if _, err := ParseSpecs([]string{bad}); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}

// A source that can't say how often it polls is left alone, rather than
// counting as stale after no time at all.
func TestWatchLeavesSourcesWithNoIntervalAlone(t *testing.T) {
	f := &fakePolled{ready: make(chan struct{})}
	if got := Watch("jira", f, 0, nil); got != Source(f) {
		t.Fatalf("Watch wrapped a source with no poll interval")
	}
}
