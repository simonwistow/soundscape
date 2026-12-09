package betterstack

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testSource(c *Client) *Source {
	return &Source{Client: c, Interval: 30 * time.Second, tick: 5 * time.Millisecond}
}

func runFailsFast(t *testing.T, path string, code int, want ...string) {
	t.Helper()
	f, c := newFake(t)
	f.fail = map[string]int{path: code}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := testSource(c).Run(ctx, func(int64, map[string]float64) { t.Error("emitted after a failed first poll") })
	if err == nil {
		t.Fatal("Run carried on")
	}
	for _, w := range append(want, path) {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q doesn't mention %q", err, w)
		}
	}
	if strings.Contains(err.Error(), "tok ") || strings.Contains(err.Error(), "Bearer") {
		t.Errorf("error %q shows the token", err)
	}
}

func TestRunFailsFastOn401(t *testing.T) {
	runFailsFast(t, "/api/v4/monitors", http.StatusUnauthorized, "token rejected", "Uptime")
}

func TestRunFailsFastOn403(t *testing.T) {
	runFailsFast(t, "/api/v4/heartbeats", http.StatusForbidden, "token lacks permission for /api/v4/heartbeats")
}

func TestRunFailsFastOn422(t *testing.T) {
	runFailsFast(t, "/api/v8/incidents", http.StatusUnprocessableEntity, "team=t123")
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
		t.Fatalf("Run: %v", err)
	}
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatal("timed out")
	}
	mu.Lock()
	defer mu.Unlock()
	return ticks
}

func TestRunKeepsLastGoodLevelsOnFailure(t *testing.T) {
	f, c := newFake(t)
	f.monitors = []string{"up", "up", "up"}
	src := testSource(c)
	var clock atomic.Int64
	src.now = func() time.Time { return t0.Add(time.Duration(clock.Add(1)) * time.Second) }
	polls := 0
	src.sleep = func(ctx context.Context, d time.Duration) bool {
		polls++
		if polls == 1 {
			f.set(func(f *fakeAPI) { f.fail = map[string]int{"/api/v4/monitors": 500} })
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Millisecond):
			return true
		}
	}
	src.jitter = func() float64 { return 0.5 }

	ticks := collect(t, src, func(ts []map[string]float64) bool {
		return ts[len(ts)-1]["poll_failures"] >= 3
	})
	prevStale, prevFailures := -1.0, -1.0
	for i, m := range ticks {
		if m["monitors_up"] != 3 || m["monitors_total"] != 3 {
			t.Fatalf("tick %d lost the last good levels: %v", i, m)
		}
		if m["stale_s"] <= prevStale || m["poll_failures"] < prevFailures {
			t.Errorf("tick %d: stale_s %v (was %v), poll_failures %v (was %v)", i, m["stale_s"], prevStale, m["poll_failures"], prevFailures)
		}
		prevStale, prevFailures = m["stale_s"], m["poll_failures"]
	}
}

func TestBackoffHonoursRetryAfterAndCaps(t *testing.T) {
	mid := 0.5 // no jitter
	for _, tc := range []struct {
		failures   int
		retryAfter time.Duration
		want       time.Duration
	}{
		{1, 0, time.Minute},
		{2, 0, 2 * time.Minute},
		{3, 0, 4 * time.Minute},
		{4, 0, 5 * time.Minute},
		{30, 0, 5 * time.Minute},
		{1, 3 * time.Minute, 3 * time.Minute},
		{1, 10 * time.Second, time.Minute},
		{4, 10 * time.Minute, 10 * time.Minute},
	} {
		if got := backoff(30*time.Second, tc.failures, tc.retryAfter, mid); got != tc.want {
			t.Errorf("backoff(30s, %d, %v) = %v, want %v", tc.failures, tc.retryAfter, got, tc.want)
		}
	}
	if lo, hi := backoff(30*time.Second, 1, 0, 0), backoff(30*time.Second, 1, 0, 0.999999); lo < 48*time.Second || hi > 72*time.Second || lo >= hi {
		t.Errorf("jitter range %v..%v, want within ±20%% of 1m", lo, hi)
	}
	if hi := backoff(30*time.Second, 9, 0, 0.999999); hi > 5*time.Minute {
		t.Errorf("jittered backoff %v passes the 5m cap", hi)
	}

	// The poll loop waits for it: a 429's Retry-After, then the backoff,
	// then the interval again once a poll succeeds.
	f, c := newFake(t)
	src := testSource(c)
	src.jitter = func() float64 { return mid }
	var mu sync.Mutex
	var waits []time.Duration
	src.sleep = func(ctx context.Context, d time.Duration) bool {
		mu.Lock()
		waits = append(waits, d)
		n := len(waits)
		mu.Unlock()
		switch n {
		case 1:
			f.set(func(f *fakeAPI) { f.fail, f.retryAfter = map[string]int{"/api/v4/monitors": 429}, "100" })
		case 2:
			f.set(func(f *fakeAPI) { f.fail = map[string]int{"/api/v4/monitors": 503} })
		case 3:
			f.set(func(f *fakeAPI) { f.fail = nil })
		case 4:
		default:
			<-ctx.Done()
			return false
		}
		return true
	}
	collect(t, src, func([]map[string]float64) bool {
		mu.Lock()
		defer mu.Unlock()
		return len(waits) >= 5
	})
	mu.Lock()
	defer mu.Unlock()
	want := []time.Duration{30 * time.Second, 100 * time.Second, 2 * time.Minute, 30 * time.Second}
	for i, w := range want {
		if waits[i] != w {
			t.Errorf("wait %d = %v, want %v (all %v)", i, waits[i], w, waits)
		}
	}
}

func TestRunEmitsEventRatesOnce(t *testing.T) {
	f, c := newFake(t)
	src := testSource(c)
	polled := make(chan struct{})
	n := 0
	src.sleep = func(ctx context.Context, d time.Duration) bool {
		n++
		if n == 1 {
			f.set(func(f *fakeAPI) { f.open = []fakeIncident{{ID: "1", Status: "Started"}} })
			return true
		}
		if n == 2 {
			close(polled)
		}
		<-ctx.Done()
		return false
	}
	seenAfter := 0
	ticks := collect(t, src, func(ts []map[string]float64) bool {
		select {
		case <-polled:
		default:
			return false
		}
		if ts[len(ts)-1]["incidents_started"] > 0 || seenAfter > 0 {
			seenAfter++
		}
		return seenAfter >= 3
	})
	nonzero := 0
	for _, m := range ticks {
		if m["incidents_started"] > 0 {
			nonzero++
		}
		for _, k := range []string{"incidents_started", "incidents_acknowledged", "incidents_resolved", "incidents_reopened", "webhooks_received", "stale_s", "poll_failures", "incidents_open"} {
			if _, ok := m[k]; !ok {
				t.Errorf("tick lacks %s: %v", k, m)
			}
		}
	}
	if nonzero != 1 {
		t.Errorf("incidents_started was non-zero in %d ticks, want 1", nonzero)
	}
	if last := ticks[len(ticks)-1]; last["incidents_open"] != 1 || last["incidents_started"] != 0 {
		t.Errorf("last tick = %v", last)
	}
}

func TestRunFailsFastOn404(t *testing.T) {
	runFailsFast(t, "/api/v4/monitors", http.StatusNotFound, "HTTP 404")
}

// A first poll that fails for a passing reason, such as a 5xx or a 429,
// is retried with the same backoff as later polls, honouring Retry-After,
// and the source starts once a poll succeeds.
func TestRunRetriesTransientFirstPollFailures(t *testing.T) {
	for _, tc := range []struct {
		code       int
		retryAfter string
		want       time.Duration
	}{
		{http.StatusServiceUnavailable, "", time.Minute},
		{http.StatusInternalServerError, "", time.Minute},
		{http.StatusTooManyRequests, "100", 100 * time.Second},
	} {
		t.Run(http.StatusText(tc.code), func(t *testing.T) {
			f, c := newFake(t)
			f.monitors = []string{"up", "up"}
			f.fail, f.retryAfter = map[string]int{"/api/v4/monitors": tc.code}, tc.retryAfter
			src := testSource(c)
			src.jitter = func() float64 { return 0.5 }
			var mu sync.Mutex
			var waits []time.Duration
			src.sleep = func(ctx context.Context, d time.Duration) bool {
				mu.Lock()
				waits = append(waits, d)
				n := len(waits)
				mu.Unlock()
				if n == 1 {
					f.set(func(f *fakeAPI) { f.fail = nil })
					return true
				}
				<-ctx.Done()
				return false
			}
			ticks := collect(t, src, func([]map[string]float64) bool { return true })
			if len(ticks) == 0 || ticks[0]["monitors_up"] != 2 {
				t.Fatalf("ticks = %v, want the retried poll's levels", ticks)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(waits) == 0 || waits[0] != tc.want {
				t.Errorf("waits = %v, want %v first", waits, tc.want)
			}
		})
	}
}

// A network failure at launch is retried too.
func TestRunRetriesFirstPollNetworkFailure(t *testing.T) {
	f, c := newFake(t)
	f.monitors = []string{"down"}
	good := c.BaseURL
	c.BaseURL = "http://127.0.0.1:1" // nothing listens on port 1
	src := testSource(c)
	src.jitter = func() float64 { return 0.5 }
	n := 0
	src.sleep = func(ctx context.Context, d time.Duration) bool {
		n++
		if n == 1 {
			c.BaseURL = good
			return true
		}
		<-ctx.Done()
		return false
	}
	ticks := collect(t, src, func([]map[string]float64) bool { return true })
	if len(ticks) == 0 || ticks[0]["monitors_down"] != 1 {
		t.Fatalf("ticks = %v, want the retried poll's levels", ticks)
	}
}

// Stopping the source while it waits to retry the first poll isn't an
// error.
func TestRunStoppedDuringFirstPollRetryReturnsNil(t *testing.T) {
	f, c := newFake(t)
	f.fail = map[string]int{"/api/v4/monitors": http.StatusServiceUnavailable}
	src := testSource(c)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	src.sleep = func(context.Context, time.Duration) bool {
		cancel()
		return false
	}
	if err := src.Run(ctx, func(int64, map[string]float64) { t.Error("emitted before a good poll") }); err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
}

// Metrics names exactly what a tick holds, with webhooks on.
func TestMetricsNameEverySnapshotKey(t *testing.T) {
	f, c := newFake(t)
	f.monitors = []string{"up"}
	r, err := c.poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st := newState()
	st.apply(r, t0)
	m := st.snapshot(t0, 1)
	for k := range m {
		if !slices.Contains(Metrics, k) {
			t.Errorf("a tick holds %q, which isn't in Metrics", k)
		}
	}
	for _, k := range Metrics {
		if _, ok := m[k]; !ok {
			t.Errorf("Metrics names %q, which a tick doesn't hold", k)
		}
	}
}
