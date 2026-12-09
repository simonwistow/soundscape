package sentry

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	uptimePath   = "/api/0/organizations/ORG/uptime/"
	monitorsPath = "/api/0/organizations/ORG/monitors/"
)

// listServer answers path with body and every other path with 404.
func listServer(t *testing.T, path, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPollUptimeCountsFailed(t *testing.T) {
	srv := listServer(t, uptimePath, `[
		{"id":"1","name":"web","status":"active","uptimeStatus":1,"url":"https://example.com"},
		{"id":"2","name":"api","status":"active","uptimeStatus":2,"url":"https://api.example.com"},
		{"id":"3","name":"old","status":"disabled","uptimeStatus":2,"url":"https://old.example.com"}
	]`)
	got, err := testSource(srv).uptimeDown(context.Background())
	if err != nil || got != 1 {
		t.Errorf("uptimeDown() = %v, %v; want 1, nil", got, err)
	}
}

func TestPollCronsCountsErrorEnvironments(t *testing.T) {
	srv := listServer(t, monitorsPath, `[
		{"id":"a","slug":"nightly","status":"active","isMuted":false,"environments":[
			{"name":"production","status":"error","isMuted":false},
			{"name":"staging","status":"ok","isMuted":false}]},
		{"id":"b","slug":"retired","status":"disabled","isMuted":false,"environments":[
			{"name":"production","status":"error","isMuted":false}]},
		{"id":"c","slug":"new","status":"active","isMuted":false,"environments":[]},
		{"id":"d","slug":"noisy","status":"active","isMuted":false,"environments":[
			{"name":"production","status":"error","isMuted":true}]},
		{"id":"e","slug":"muted","status":"active","isMuted":true,"environments":[
			{"name":"production","status":"error","isMuted":false}]}
	]`)
	got, err := testSource(srv).cronsFailing(context.Background())
	if err != nil || got != 1 {
		t.Errorf("cronsFailing() = %v, %v; want 1, nil", got, err)
	}
}

// Sentry pages with a Link header; the source follows its cursor while
// results="true", for at most ten pages.
func TestPollMonitorsFollowsCursor(t *testing.T) {
	var cursors []string
	var mu sync.Mutex
	var endless atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cursor := r.URL.Query().Get("cursor")
		mu.Lock()
		cursors = append(cursors, cursor)
		mu.Unlock()
		page := 0
		fmt.Sscanf(cursor, "0:%d:0", &page)
		page /= 100
		more := endless.Load() || page == 0
		next := fmt.Sprintf("0:%d:0", (page+1)*100)
		// The next link points elsewhere; only its cursor is used.
		w.Header().Set("Link", fmt.Sprintf(`<https://elsewhere.example/api/0/organizations/ORG/uptime/?cursor=%s>; rel="previous"; results="false"; cursor="0:0:1", <https://elsewhere.example/api/0/organizations/ORG/uptime/?cursor=%s>; rel="next"; results="%v"; cursor="%s"`, cursor, next, more, next))
		w.Write([]byte(`[{"status":"active","uptimeStatus":2}]`))
	}))
	defer srv.Close()

	got, err := testSource(srv).uptimeDown(context.Background())
	if err != nil || got != 2 {
		t.Errorf("uptimeDown() over two pages = %v, %v; want 2, nil", got, err)
	}
	mu.Lock()
	first := slices.Clone(cursors)
	mu.Unlock()
	if want := []string{"", "0:100:0"}; !slices.Equal(first, want) {
		t.Errorf("cursors = %q, want %q", first, want)
	}

	mu.Lock()
	cursors = nil
	mu.Unlock()
	endless.Store(true)
	got, err = testSource(srv).uptimeDown(context.Background())
	mu.Lock()
	n := len(cursors)
	mu.Unlock()
	if err != nil || got != 10 || n != 10 {
		t.Errorf("uptimeDown() with endless pages = %v, %v after %d requests; want 10, nil after 10", got, err, n)
	}
}

func TestPollMonitorsPassesFilters(t *testing.T) {
	var mu sync.Mutex
	paths := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if !slices.Equal(q["project"], []string{"web", "42"}) || !slices.Equal(q["environment"], []string{"production"}) {
			t.Errorf("%s: project %q environment %q", r.URL.Path, q["project"], q["environment"])
		}
		if q.Get("per_page") != "100" {
			t.Errorf("%s: per_page = %q, want 100", r.URL.Path, q.Get("per_page"))
		}
		if a := r.Header.Get("Authorization"); a != "Bearer TOKEN" {
			t.Errorf("%s: Authorization = %q, want Bearer TOKEN", r.URL.Path, a)
		}
		if ua := r.Header.Get("User-Agent"); ua != userAgent {
			t.Errorf("%s: User-Agent = %q", r.URL.Path, ua)
		}
		mu.Lock()
		paths[r.URL.Path] = true
		mu.Unlock()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	s := testSource(srv)
	s.Projects = []string{"web", "42"}
	s.Environments = []string{"production"}
	if _, err := s.uptimeDown(context.Background()); err != nil {
		t.Errorf("uptimeDown() = %v", err)
	}
	if _, err := s.cronsFailing(context.Background()); err != nil {
		t.Errorf("cronsFailing() = %v", err)
	}
	if !paths[uptimePath] || !paths[monitorsPath] {
		t.Errorf("requested %v, want both %s and %s", paths, uptimePath, monitorsPath)
	}
}

// captureLog sends the log to a buffer until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return buf.Write(p)
	}))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A failing monitor poll leaves its level out, is logged once, and
// neither stops startup nor slows the events polls.
func TestMonitorsFailureIsBestEffort(t *testing.T) {
	var events atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case uptimePath:
			// Were these headers heeded, the next poll would wait an hour.
			w.Header().Set(headerRemains, "0")
			w.Header().Set(headerResetsAt, "4600")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"detail":"You do not have permission to perform this action."}`))
		case monitorsPath:
			w.Write([]byte(`[{"status":"active","isMuted":false,"environments":[{"status":"error","isMuted":false}]}]`))
		default:
			events.Add(1)
			w.Write([]byte(goodBody(r)))
		}
	}))
	defer srv.Close()
	logs := captureLog(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticks := make(chan map[string]float64)
	done := make(chan error, 1)
	go func() {
		done <- testSource(srv).Run(ctx, func(_ int64, m map[string]float64) {
			select {
			case ticks <- m:
			case <-ctx.Done():
			}
		})
	}()

	var m map[string]float64
	for events.Load() < 3*int32(len(queries)) {
		select {
		case m = <-ticks:
		case err := <-done:
			t.Fatalf("Run returned %v", err)
		case <-ctx.Done():
			t.Fatalf("only %d events requests before the deadline, want three polls", events.Load())
		}
	}
	m = <-ticks
	if m["crons_failing"] != 1 {
		t.Errorf("tick crons_failing = %v, want 1", m["crons_failing"])
	}
	if v, ok := m["uptime_down"]; ok {
		t.Errorf("tick uptime_down = %v, want it left out", v)
	}
	cancel()
	<-done
	if n := strings.Count(logs.String(), "403"); n != 1 {
		t.Errorf("the 403 was logged %d times, want once:\n%s", n, logs)
	}
}

// A level holds between polls, and through a failed one.
func TestMonitorLevelsHeldBetweenPolls(t *testing.T) {
	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case uptimePath:
			w.Write([]byte(`[{"status":"active","uptimeStatus":2},{"status":"active","uptimeStatus":2}]`))
		case monitorsPath:
			w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	captureLog(t)

	s := testSource(srv)
	st := newState(false)
	var mu sync.Mutex
	if m := st.metrics(time.Unix(1200, 0)); len(pick(m, "uptime_down", "crons_failing")) != 0 {
		t.Errorf("metrics before a monitor poll = %v, want no monitor levels", m)
	}
	s.pollMonitors(context.Background(), st, &mu)
	want := map[string]float64{"uptime_down": 2, "crons_failing": 0}
	for i := range 2 {
		if got := pick(st.metrics(time.Unix(1200+int64(i), 0)), "uptime_down", "crons_failing"); !equal(got, want) {
			t.Errorf("metrics tick %d after a poll = %v, want %v", i, got, want)
		}
	}
	broken.Store(true)
	s.pollMonitors(context.Background(), st, &mu)
	if got := pick(st.metrics(time.Unix(1300, 0)), "uptime_down", "crons_failing"); !equal(got, want) {
		t.Errorf("metrics after a failed poll = %v, want the last good %v", got, want)
	}
}

// A slow monitor endpoint holds up neither the first tick nor the events
// polls, which keep to Interval.
func TestSlowMonitorsKeepOffTheEventsCadence(t *testing.T) {
	var events atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case uptimePath:
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			w.Write([]byte(`[]`))
		case monitorsPath:
			w.Write([]byte(`[]`))
		default:
			events.Add(1)
			w.Write([]byte(goodBody(r)))
		}
	}))
	defer srv.Close()
	captureLog(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := make(chan struct{}, 1)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- testSource(srv).Run(ctx, func(int64, map[string]float64) {
			select {
			case ticks <- struct{}{}:
			default:
			}
		})
	}()

	select {
	case <-ticks:
		if d := time.Since(start); d > 150*time.Millisecond {
			t.Errorf("first tick after %v, want it before the monitors answer", d)
		}
	case err := <-done:
		t.Fatalf("Run returned %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("no tick")
	}
	// At a 5ms Interval, ten polls take about 50ms; a 300ms monitor poll
	// in each cycle would make them take three seconds.
	deadline := time.After(time.Second)
	for events.Load() < 10*int32(len(queries)) {
		select {
		case <-deadline:
			t.Fatalf("only %d events requests in a second, want ten polls", events.Load())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	<-done
}
