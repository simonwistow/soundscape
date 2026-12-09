package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

var api = Repo{Owner: "acme", Name: "api", Branch: "main"}

func pollOnce(t *testing.T, c *Client, repos ...Repo) pollResult {
	t.Helper()
	r, err := c.poll(context.Background(), repos)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func levels(t *testing.T, c *Client, repos ...Repo) map[string]float64 {
	t.Helper()
	st := newState()
	st.apply(pollOnce(t, c, repos...), t0)
	return st.snapshot(t0, 1)
}

func TestQueuedAndRunning(t *testing.T) {
	f, c := newFake(t)
	f.runs["acme/api"] = []fakeRun{
		{ID: 6, Workflow: 1, Branch: "main", Status: "queued"},
		{ID: 5, Workflow: 1, Branch: "feature", Status: "requested"},
		{ID: 4, Workflow: 2, Branch: "main", Status: "waiting"},
		{ID: 3, Workflow: 2, Branch: "x", Status: "pending"},
		{ID: 2, Workflow: 1, Branch: "main", Status: "in_progress"},
		{ID: 1, Workflow: 1, Branch: "main", Status: "success"},
	}
	m := levels(t, c, api)
	if m["runs_queued"] != 4 || m["runs_in_progress"] != 1 {
		t.Errorf("queued %v, in progress %v; want 4 and 1", m["runs_queued"], m["runs_in_progress"])
	}
	for _, call := range f.calls {
		if !strings.Contains(call, "per_page=50") || !strings.Contains(call, "exclude_pull_requests=true") {
			t.Errorf("call %s", call)
		}
	}
}

// A branch is red while any workflow's latest decisive run on it failed.
func TestBranchesRed(t *testing.T) {
	f, c := newFake(t)
	f.runs["acme/api"] = []fakeRun{
		{ID: 4, Workflow: 2, Branch: "main", Status: "failure", Created: ago(5 * time.Minute)},
		{ID: 3, Workflow: 1, Branch: "main", Status: "success", Created: ago(6 * time.Minute)},
		{ID: 2, Workflow: 2, Branch: "feature", Status: "success", Created: ago(7 * time.Minute)},
		{ID: 1, Workflow: 1, Branch: "main", Status: "failure", Created: ago(8 * time.Minute)},
	}
	if m := levels(t, c, api); m["branches_red"] != 1 || m["red_for_s"] != 300 {
		t.Errorf("one workflow failed: red %v for %vs, want 1 for 300s", m["branches_red"], m["red_for_s"])
	}

	// Cancelled, skipped and the like say nothing either way.
	for _, status := range []string{"cancelled", "skipped", "neutral", "stale", "action_required"} {
		f.set(func(f *fakeAPI) {
			f.runs["acme/api"] = append([]fakeRun{{ID: 9, Workflow: 2, Branch: "main", Status: status, Created: ago(time.Minute)}}, f.runs["acme/api"]...)
		})
		if m := levels(t, c, api); m["branches_red"] != 1 {
			t.Errorf("after a %s run: red %v, want 1", status, m["branches_red"])
		}
		f.set(func(f *fakeAPI) { f.runs["acme/api"] = f.runs["acme/api"][1:] })
	}

	f.set(func(f *fakeAPI) {
		f.runs["acme/api"] = append([]fakeRun{{ID: 5, Workflow: 2, Branch: "main", Status: "success", Created: ago(time.Minute)}}, f.runs["acme/api"]...)
	})
	if m := levels(t, c, api); m["branches_red"] != 0 || m["red_for_s"] != 0 {
		t.Errorf("after a success: red %v for %vs, want 0", m["branches_red"], m["red_for_s"])
	}

	for _, status := range []string{"timed_out", "startup_failure"} {
		f.set(func(f *fakeAPI) {
			f.runs["acme/api"] = append([]fakeRun{{ID: 6, Workflow: 1, Branch: "main", Status: status, Created: ago(30 * time.Second)}}, f.runs["acme/api"]...)
		})
		if m := levels(t, c, api); m["branches_red"] != 1 {
			t.Errorf("after %s: red %v, want 1", status, m["branches_red"])
		}
		f.set(func(f *fakeAPI) { f.runs["acme/api"] = f.runs["acme/api"][1:] })
	}
}

// A pull request from a fork's main lists as a run on main, but it isn't
// a build of the repo's own main.
func TestForkPullRequestDoesNotTurnBranchRed(t *testing.T) {
	f, c := newFake(t)
	f.runs["acme/api"] = []fakeRun{
		{ID: 2, Workflow: 1, Branch: "main", Status: "failure", Created: ago(time.Minute), Head: "someone/api"},
		{ID: 1, Workflow: 1, Branch: "main", Status: "success", Created: ago(time.Hour)},
	}
	if m := levels(t, c, api); m["branches_red"] != 0 || m["red_for_s"] != 0 {
		t.Errorf("a fork's failed run: red %v for %vs, want 0", m["branches_red"], m["red_for_s"])
	}
}

// red_for_s runs from the oldest of the failures in a row, of the
// workflow that has been red longest, and counts each repo once.
func TestRedForGrowsFromOldestFailure(t *testing.T) {
	f, c := newFake(t)
	f.branches["acme/web"] = "trunk"
	f.runs["acme/api"] = []fakeRun{
		{ID: 5, Workflow: 1, Branch: "main", Status: "failure", Created: ago(10 * time.Minute)},
		{ID: 4, Workflow: 1, Branch: "main", Status: "cancelled", Created: ago(15 * time.Minute)},
		{ID: 3, Workflow: 1, Branch: "main", Status: "failure", Created: ago(20 * time.Minute)},
		{ID: 2, Workflow: 1, Branch: "main", Status: "success", Created: ago(30 * time.Minute)},
		{ID: 1, Workflow: 1, Branch: "main", Status: "failure", Created: ago(40 * time.Minute)},
		{ID: 6, Workflow: 3, Branch: "main", Status: "failure", Created: ago(2 * time.Minute)},
	}
	f.runs["acme/web"] = []fakeRun{
		{ID: 7, Workflow: 9, Branch: "trunk", Status: "failure", Created: ago(5 * time.Minute)},
	}
	web := Repo{Owner: "acme", Name: "web", Branch: "trunk"}
	st := newState()
	st.apply(pollOnce(t, c, api, web), t0)
	m := st.snapshot(t0, 1)
	if m["branches_red"] != 2 || m["red_for_s"] != 1200 {
		t.Errorf("red %v for %vs, want 2 for 1200s", m["branches_red"], m["red_for_s"])
	}
	if m := st.snapshot(t0.Add(time.Minute), 1); m["red_for_s"] != 1260 {
		t.Errorf("a minute later red_for_s = %v, want 1260", m["red_for_s"])
	}
}

func testSource(c *Client, repos ...Repo) *Source {
	return &Source{Client: c, Repos: repos, Interval: 30 * time.Second, tick: 5 * time.Millisecond}
}

// collect runs src until done says stop, returning every tick emitted.
func collect(t *testing.T, src *Source, done func([]map[string]float64) bool) []map[string]float64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	var ticks []map[string]float64
	errc := make(chan error, 1)
	go func() {
		errc <- src.Run(ctx, func(_ int64, m map[string]float64) {
			mu.Lock()
			defer mu.Unlock()
			ticks = append(ticks, m)
			if done(ticks) {
				cancel()
			}
		})
	}()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatal("timed out")
	}
	mu.Lock()
	defer mu.Unlock()
	return ticks
}

// Without branch=, startup reads each repo's default branch; with it,
// it doesn't ask.
func TestBranchDefaultsAndOverride(t *testing.T) {
	f, c := newFake(t)
	f.branches["acme/api"] = "trunk"
	f.runs["acme/api"] = []fakeRun{{ID: 1, Workflow: 1, Branch: "trunk", Status: "failure", Created: ago(time.Minute)}}
	ticks := collect(t, testSource(c, Repo{Owner: "acme", Name: "api"}), func(m []map[string]float64) bool { return len(m) > 0 })
	if ticks[0]["branches_red"] != 1 {
		t.Errorf("default branch trunk: red %v, want 1", ticks[0]["branches_red"])
	}

	f, c = newFake(t)
	f.runs["acme/api"] = []fakeRun{{ID: 1, Workflow: 1, Branch: "release", Status: "failure", Created: ago(time.Minute)}}
	ticks = collect(t, testSource(c, Repo{Owner: "acme", Name: "api", Branch: "release"}), func(m []map[string]float64) bool { return len(m) > 0 })
	if ticks[0]["branches_red"] != 1 {
		t.Errorf("branch=release: red %v, want 1", ticks[0]["branches_red"])
	}
	for _, call := range f.calls {
		if call == "/repos/acme/api" {
			t.Error("asked for the default branch despite branch=")
		}
		if strings.Contains(call, "status=completed") && !strings.Contains(call, "branch=release") {
			t.Errorf("call %s, want branch=release", call)
		}
	}
}

func runFailsFast(t *testing.T, path string, code int, headers map[string]string, want ...string) {
	t.Helper()
	f, c := newFake(t)
	f.fail = map[string]int{path: code}
	f.headers = headers
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := testSource(c, Repo{Owner: "acme", Name: "api"}).Run(ctx, func(int64, map[string]float64) { t.Error("emitted after a failed startup") })
	if err == nil {
		t.Fatal("Run carried on")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q doesn't mention %q", err, w)
		}
	}
	if strings.Contains(err.Error(), "fake-token") {
		t.Errorf("error %q shows the token", err)
	}
}

func TestRunFailsFastOnSetupMistakes(t *testing.T) {
	runFailsFast(t, "/repos/acme/api", http.StatusNotFound, nil, "acme/api", "private", "approve")
	runFailsFast(t, "/repos/acme/api/actions/runs", http.StatusNotFound, nil, "acme/api", "private")
	runFailsFast(t, "/repos/acme/api", http.StatusUnauthorized, nil, "token rejected")
	runFailsFast(t, "/repos/acme/api/actions/runs", http.StatusForbidden, nil, "Actions: read")
}

// Failures keep the last good levels, and the diagnostics rise.
func TestFailuresHoldLevels(t *testing.T) {
	f, c := newFake(t)
	f.runs["acme/api"] = []fakeRun{{ID: 1, Workflow: 1, Branch: "main", Status: "in_progress"}}
	st := newState()
	st.apply(pollOnce(t, c, api), t0)
	st.fail()
	st.fail()
	m := st.snapshot(t0.Add(90*time.Second), 1)
	if m["runs_in_progress"] != 1 || m["poll_failures"] != 2 || m["stale_s"] != 90 {
		t.Errorf("after two failures: %v", m)
	}
	st.apply(pollOnce(t, c, api), t0.Add(100*time.Second))
	if m := st.snapshot(t0.Add(100*time.Second), 1); m["poll_failures"] != 0 || m["stale_s"] != 0 {
		t.Errorf("after a good poll: %v", m)
	}
}

func TestBackoff(t *testing.T) {
	interval := 30 * time.Second
	if got := backoff(interval, 1, 0, 0.5); got != time.Minute {
		t.Errorf("one failure: %v, want 1m", got)
	}
	if got := backoff(interval, 3, 0, 0.5); got != 4*time.Minute {
		t.Errorf("three failures: %v, want 4m", got)
	}
	if got := backoff(interval, 20, 0, 0.99); got != maxBackoff {
		t.Errorf("many failures: %v, want %v", got, maxBackoff)
	}
	if got := backoff(interval, 1, 10*time.Minute, 0.5); got != 10*time.Minute {
		t.Errorf("with a long retry-after: %v", got)
	}
}

// A 5xx backs off; a rate limit waits at least as long as GitHub says,
// and no requests left waits until the reset even after a good poll.
func TestWaits(t *testing.T) {
	interval := 30 * time.Second
	if got := nextWait(&APIError{Status: 502}, interval, 1, 0.5, 0); got != time.Minute {
		t.Errorf("502: %v, want 1m", got)
	}
	limited := &APIError{Status: 403, RetryAfter: 20 * time.Minute, RateLimited: true}
	if got := nextWait(limited, interval, 1, 0.5, 0); got != 20*time.Minute {
		t.Errorf("rate limited until the reset: %v, want 20m", got)
	}
	if got := nextWait(errors.New("connection reset"), interval, 2, 0.5, 0); got != 2*time.Minute {
		t.Errorf("network error: %v, want 2m", got)
	}
	if got := nextWait(nil, interval, 0, 0.5, 0); got != interval {
		t.Errorf("good poll: %v, want the interval", got)
	}
	if got := nextWait(nil, interval, 0, 0.5, 3*time.Minute); got != 3*time.Minute {
		t.Errorf("good poll, none left: %v, want 3m", got)
	}
}
