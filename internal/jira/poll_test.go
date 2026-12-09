package jira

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
	return &Source{
		Client:   c,
		Scope:    `project in ("OPS")`,
		SLAs:     []string{"Time to resolution", "Time to first response"},
		Waiting:  "Waiting for support",
		Interval: 60 * time.Second,
		tick:     5 * time.Millisecond,
	}
}

// fastSleep stands in for the wait between polls, calling each with the
// wait asked for.
func fastSleep(each func(d time.Duration)) func(ctx context.Context, d time.Duration) bool {
	return func(ctx context.Context, d time.Duration) bool {
		if each != nil {
			each(d)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Millisecond):
			return true
		}
	}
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

func TestPollQueries(t *testing.T) {
	f, c := newFake(t)
	src := testSource(c)
	src.sleep = fastSleep(nil)
	collect(t, src, func(ts []map[string]float64) bool { return len(ts) >= 1 })

	sent := f.sent()
	for _, want := range []string{
		`(project in ("OPS")) AND status = "Waiting for support"`,
		`(project in ("OPS")) AND resolution = EMPTY AND ("Time to resolution" = breached() OR "Time to first response" = breached())`,
	} {
		if !slices.Contains(sent, want) {
			t.Errorf("no query %s in %q", want, sent)
		}
	}
}

func TestPollLevelsAndBreaches(t *testing.T) {
	f, c := newFake(t)
	f.waiting, f.breached = 2, []string{"OPS-1"}
	src := testSource(c)
	polls := 0
	ticked := make(chan struct{})
	src.sleep = fastSleep(func(time.Duration) {
		polls++
		if polls == 1 {
			<-ticked // the seed's levels reach a tick first
			f.set(func(f *fakeAPI) { f.waiting, f.breached = 6, []string{"OPS-1", "OPS-9"} })
		}
	})
	var breaches float64
	ticks := collect(t, src, func(ts []map[string]float64) bool {
		if len(ts) == 1 {
			close(ticked)
		}
		breaches += ts[len(ts)-1]["sla_breached"]
		return ts[len(ts)-1]["requests_waiting"] == 6
	})
	if first := ticks[0]; first["requests_waiting"] != 2 || first["sla_breached_open"] != 1 || first["sla_breached"] != 0 {
		t.Errorf("first tick = %v", first)
	}
	last := ticks[len(ticks)-1]
	if last["sla_breached_open"] != 2 || breaches <= 0 {
		t.Errorf("last tick %v, breaches seen %v", last, breaches)
	}
}

func TestPollWithoutSLAOrWaiting(t *testing.T) {
	f, c := newFake(t)
	src := testSource(c)
	src.SLAs, src.Waiting = nil, ""
	src.sleep = fastSleep(nil)
	ticks := collect(t, src, func(ts []map[string]float64) bool { return len(ts) >= 2 })
	for _, q := range f.sent() {
		if k := kindOf(q); k == "sla" || k == "waiting" {
			t.Errorf("query sent with sla= and waiting= empty: %s", q)
		}
	}
	if m := ticks[0]; m["requests_waiting"] != 0 || m["sla_breached_open"] != 0 {
		t.Errorf("tick = %v", m)
	}
}

func runFailsFast(t *testing.T, kind string, code int, want ...string) {
	t.Helper()
	f, c := newFake(t)
	f.fail = map[string]int{kind: code}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := testSource(c).Run(ctx, func(int64, map[string]float64) { t.Error("emitted after a failed first poll") })
	if err == nil {
		t.Fatal("Run carried on")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q doesn't mention %q", err, w)
		}
	}
	if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), testEmail) {
		t.Errorf("error %q shows a credential", err)
	}
}

// With sla= and waiting= empty, startup still asks Jira something, so
// a bad token, site or JQL still ends the run.
func TestRunFailsFastWithoutSLAOrWaiting(t *testing.T) {
	f, c := newFake(t)
	f.fail = map[string]int{"scope": http.StatusUnauthorized}
	src := testSource(c)
	src.SLAs, src.Waiting = nil, ""
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := src.Run(ctx, func(int64, map[string]float64) { t.Error("emitted after a failed first poll") })
	if err == nil || !strings.Contains(err.Error(), "JIRA_API_TOKEN") {
		t.Fatalf("Run = %v, want an error about the credentials", err)
	}
}

func TestRunFailsFastOn400(t *testing.T) {
	runFailsFast(t, "sla", http.StatusBadRequest, "sla=", "waiting=", "JQL")
}

func TestRunFailsFastOn401(t *testing.T) {
	runFailsFast(t, "waiting", http.StatusUnauthorized, "JIRA_EMAIL", "JIRA_API_TOKEN")
}

func TestRunFailsFastOn403(t *testing.T) {
	runFailsFast(t, "waiting", http.StatusForbidden, "permission")
}

func TestRunFailsFastOn404(t *testing.T) {
	runFailsFast(t, "sla", http.StatusNotFound, "url=")
}

// A 429 at startup is retried, no sooner than Retry-After says.
func TestStartupHonoursRetryAfter(t *testing.T) {
	f, c := newFake(t)
	f.fail, f.retryAfter = map[string]int{"waiting": http.StatusTooManyRequests}, "300"
	src := testSource(c)
	src.jitter = func() float64 { return 0 }
	var waits []time.Duration
	src.sleep = fastSleep(func(d time.Duration) {
		waits = append(waits, d)
		f.set(func(f *fakeAPI) { f.fail = nil })
	})
	collect(t, src, func(ts []map[string]float64) bool { return true })
	if len(waits) == 0 || waits[0] < 300*time.Second {
		t.Errorf("waits = %v, want the first at least Retry-After's 300s", waits)
	}
}

func TestRunKeepsLastGoodLevelsOnFailure(t *testing.T) {
	f, c := newFake(t)
	f.waiting = 3
	src := testSource(c)
	var clock atomic.Int64
	src.now = func() time.Time { return t0.Add(time.Duration(clock.Add(1)) * time.Second) }
	polls := 0
	var waits []time.Duration
	src.sleep = fastSleep(func(d time.Duration) {
		polls++
		waits = append(waits, d)
		if polls == 1 {
			f.set(func(f *fakeAPI) { f.fail = map[string]int{"sla": http.StatusServiceUnavailable} })
		}
	})
	src.jitter = func() float64 { return 0.5 }

	ticks := collect(t, src, func(ts []map[string]float64) bool {
		return ts[len(ts)-1]["poll_failures"] >= 3
	})
	prevStale, prevFailures := -1.0, -1.0
	for i, m := range ticks {
		if m["requests_waiting"] != 3 {
			t.Fatalf("tick %d lost the last good levels: %v", i, m)
		}
		if m["stale_s"] <= prevStale || m["poll_failures"] < prevFailures {
			t.Errorf("tick %d: stale_s %v (was %v), poll_failures %v (was %v)", i, m["stale_s"], prevStale, m["poll_failures"], prevFailures)
		}
		prevStale, prevFailures = m["stale_s"], m["poll_failures"]
	}
	if len(waits) < 3 || waits[2] <= waits[1] {
		t.Errorf("waits %v don't back off", waits)
	}
}

func TestBackoffHonoursRetryAfterAndCaps(t *testing.T) {
	mid := 0.5 // no jitter
	for _, tc := range []struct {
		failures   int
		retryAfter time.Duration
		want       time.Duration
	}{
		{1, 0, 2 * time.Minute},
		{2, 0, 4 * time.Minute},
		{5, 0, maxBackoff},
		{1, 10 * time.Minute, 10 * time.Minute},
	} {
		if got := backoff(time.Minute, tc.failures, tc.retryAfter, mid); got != tc.want {
			t.Errorf("backoff(1m, %d, %v) = %v, want %v", tc.failures, tc.retryAfter, got, tc.want)
		}
	}
}
