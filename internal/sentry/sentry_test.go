package sentry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testSource polls srv every few milliseconds and ticks faster still.
func testSource(srv *httptest.Server) *Source {
	return &Source{
		BaseURL:  srv.URL,
		Org:      "ORG",
		Token:    "TOKEN",
		Interval: 5 * time.Millisecond,
		tick:     2 * time.Millisecond,
		jitter:   func() float64 { return 1 },
		now:      func() time.Time { return time.Unix(1200, 0) },
	}
}

func TestStartupAuthFailureIsFatal(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte(`{"detail":"Invalid token"}`))
		}))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := testSource(srv).Run(ctx, func(int64, map[string]float64) {
			t.Errorf("status %d: emitted a tick", status)
		})
		ended := ctx.Err()
		cancel()
		srv.Close()
		if err == nil || ended != nil {
			t.Errorf("Run with status %d = %v, want an error before ctx ended", status, err)
			continue
		}
		for _, want := range []string{"url=", "org:read", "Invalid token", http.StatusText(status)} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("Run with status %d = %q, want it to mention %q", status, err, want)
			}
		}
	}
}

func TestStartupRetriesTransientThenEmits(t *testing.T) {
	var calls, good atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		good.Add(1)
		w.Write([]byte(goodBody(r)))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticks := make(chan map[string]float64, 1)
	go testSource(srv).Run(ctx, func(_ int64, m map[string]float64) {
		if good.Load() < 3 {
			t.Errorf("emitted %v before the first good poll", m)
		}
		select {
		case ticks <- m:
		default:
		}
	})
	var m map[string]float64
	select {
	case m = <-ticks:
	case <-ctx.Done():
		t.Fatal("no tick after a 500 then a 200")
	}
	want := map[string]float64{
		"transactions":   2,  // 120 a minute
		"spans":          20, // 1200 a minute
		"errors":         0.1,
		"p95_ms":         250,
		"failure_rate":   0.1,
		"ingest_delay_s": 12.5,
		"stale_s":        140, // 1200 - (1000 + 60)
	}
	for k, v := range want {
		if got, ok := m[k]; !ok || got != v {
			t.Errorf("tick[%s] = %v (%v), want %v", k, got, ok, v)
		}
	}
}

func TestSourceKeepsLastGoodValuesOnFailure(t *testing.T) {
	var broken atomic.Bool
	var failed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			failed.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(goodBody(r)))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticks := make(chan map[string]float64)
	go testSource(srv).Run(ctx, func(_ int64, m map[string]float64) {
		select {
		case ticks <- m:
		case <-ctx.Done():
		}
	})

	first := <-ticks
	if first["transactions"] != 2 || first["errors"] != 0.1 {
		t.Fatalf("first tick = %v, want transactions=2 errors=0.1", first)
	}
	broken.Store(true)
	for failed.Load() < 2 {
		select {
		case <-ticks:
		case <-ctx.Done():
			t.Fatal("the poller never retried")
		}
	}
	got := <-ticks
	for _, k := range []string{"transactions", "spans", "errors", "p95_ms", "failure_rate", "ingest_delay_s", "stale_s"} {
		if got[k] != first[k] {
			t.Errorf("tick after failure: %s = %v, want the last good %v", k, got[k], first[k])
		}
	}
}
