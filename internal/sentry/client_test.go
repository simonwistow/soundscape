package sentry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A minimal good events-timeseries body for whichever query asked, or
// an empty list for the monitor endpoints.
func goodBody(r *http.Request) string {
	if r.URL.Path == uptimePath || r.URL.Path == monitorsPath {
		return `[]`
	}
	q := r.URL.Query()
	var series []string
	for _, y := range q["yAxis"] {
		v := "120"
		switch {
		case q.Get("dataset") == "errors":
			v = "6"
		case y == "p95(span.duration)":
			v = "250"
		case y == "failure_rate()":
			v = "0.1"
		case q.Get("query") == "":
			v = "1200"
		}
		series = append(series, fmt.Sprintf(`{"yAxis":%q,"meta":{"valueType":"number","valueUnit":null,"interval":60000},
			"values":[{"timestamp":1000000,"value":%s,"incomplete":false},{"timestamp":1060000,"value":1,"incomplete":true}]}`, y, v))
	}
	return `{"timeSeries":[` + join(series) + `],"meta":{"ingestion":{"status":"healthy","delaySeconds":12.5,"completeThrough":1060000}}}`
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += ","
		}
		out += x
	}
	return out
}

func TestRequestQueries(t *testing.T) {
	var (
		mu       sync.Mutex
		got      []url.Values
		inFlight atomic.Int32
		overlap  atomic.Bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if inFlight.Add(1) > 1 {
			overlap.Store(true)
		}
		defer inFlight.Add(-1)
		time.Sleep(2 * time.Millisecond)
		if r.URL.Path != "/api/0/organizations/ORG/events-timeseries/" {
			t.Errorf("path = %q, want /api/0/organizations/ORG/events-timeseries/", r.URL.Path)
		}
		if a := r.Header.Get("Authorization"); a != "Bearer TOKEN" {
			t.Errorf("Authorization = %q, want Bearer TOKEN", a)
		}
		if ua := r.Header.Get("User-Agent"); ua != "soundscape (https://github.com/simonwistow/soundscape)" {
			t.Errorf("User-Agent = %q", ua)
		}
		mu.Lock()
		got = append(got, r.URL.Query())
		mu.Unlock()
		w.Write([]byte(goodBody(r)))
	}))
	defer srv.Close()

	s := &Source{BaseURL: srv.URL, Org: "ORG", Token: "TOKEN", Projects: []string{"web", "42"}, Environments: []string{"production", "staging"}}
	if _, _, err := s.poll(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if overlap.Load() {
		t.Errorf("poll made its requests in parallel, want one after another")
	}
	want := []struct {
		dataset, query string
		yAxis          []string
	}{
		{"spans", "is_transaction:true", []string{"count()", "p95(span.duration)", "failure_rate()"}},
		{"spans", "", []string{"count()"}},
		{"errors", "", []string{"count()"}},
	}
	if len(got) != len(want) {
		t.Fatalf("poll made %d requests, want %d", len(got), len(want))
	}
	for i, w := range want {
		q := got[i]
		if q.Get("dataset") != w.dataset || q.Get("query") != w.query || !slices.Equal(q["yAxis"], w.yAxis) {
			t.Errorf("request %d = dataset %q query %q yAxis %q, want %q %q %q", i, q.Get("dataset"), q.Get("query"), q["yAxis"], w.dataset, w.query, w.yAxis)
		}
		if _, ok := q["query"]; !ok && w.query != "" || ok && w.query == "" {
			t.Errorf("request %d: query present = %v, want %v", i, ok, w.query != "")
		}
		if q.Get("statsPeriod") != "10m" || q.Get("interval") != "1m" {
			t.Errorf("request %d: statsPeriod %q interval %q, want 10m 1m", i, q.Get("statsPeriod"), q.Get("interval"))
		}
		if !slices.Equal(q["project"], []string{"web", "42"}) || !slices.Equal(q["environment"], []string{"production", "staging"}) {
			t.Errorf("request %d: project %q environment %q", i, q["project"], q["environment"])
		}
	}
}

func decode(t *testing.T, body string) response {
	t.Helper()
	var r response
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return r
}

// series writes one series' JSON.
func seriesJSON(yAxis, unit string, interval float64, values string) string {
	u := "null"
	if unit != "" {
		u = strconv.Quote(unit)
	}
	return fmt.Sprintf(`{"yAxis":%q,"meta":{"valueType":"number","valueUnit":%s,"interval":%v},"values":[%s]}`, yAxis, u, interval, values)
}

func TestDecodeBuckets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		query  int // index into queries
		series []string
		prior  map[string]float64
		metric string
		want   float64
	}{
		{"newest complete bucket", 1, []string{seriesJSON("count()", "", 60000, `{"timestamp":0,"value":60,"incomplete":false},{"timestamp":60000,"value":120,"incomplete":false}`)}, nil, "spans", 2},
		{"trailing incomplete ignored", 1, []string{seriesJSON("count()", "", 60000, `{"timestamp":0,"value":120,"incomplete":false},{"timestamp":60000,"value":6000,"incomplete":true}`)}, nil, "spans", 2},
		{"newest found out of order", 1, []string{seriesJSON("count()", "", 60000, `{"timestamp":60000,"value":180,"incomplete":false},{"timestamp":0,"value":60,"incomplete":false}`)}, nil, "spans", 3},
		{"all incomplete holds", 1, []string{seriesJSON("count()", "", 60000, `{"timestamp":0,"value":120,"incomplete":true}`)}, map[string]float64{"spans": 7}, "spans", 7},
		{"null complete is 0", 2, []string{seriesJSON("count()", "", 60000, `{"timestamp":0,"value":null,"incomplete":false}`)}, map[string]float64{"errors": 7}, "errors", 0},
		{"rate over a 60000ms interval", 2, []string{seriesJSON("count()", "", 60000, `{"timestamp":0,"value":120,"incomplete":false}`)}, nil, "errors", 2},
		{"rate over a 120000ms interval", 2, []string{seriesJSON("count()", "", 120000, `{"timestamp":0,"value":120,"incomplete":false}`)}, nil, "errors", 1},
		{"no interval falls back to 60s", 2, []string{seriesJSON("count()", "", 0, `{"timestamp":0,"value":120,"incomplete":false}`)}, nil, "errors", 2},
		{"p95 in seconds", 0, []string{seriesJSON("p95(span.duration)", "second", 60000, `{"timestamp":0,"value":0.25,"incomplete":false}`)}, nil, "p95_ms", 250},
		{"p95 in ms", 0, []string{seriesJSON("p95(span.duration)", "millisecond", 60000, `{"timestamp":0,"value":250,"incomplete":false}`)}, nil, "p95_ms", 250},
		{"failure rate passed through", 0, []string{seriesJSON("failure_rate()", "", 60000, `{"timestamp":0,"value":0.125,"incomplete":false}`)}, nil, "failure_rate", 0.125},
		{"empty timeSeries is 0", 2, nil, map[string]float64{"errors": 7}, "errors", 0},
		{"missing p95 holds", 0, nil, map[string]float64{"p95_ms": 300}, "p95_ms", 300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newState(false)
			for k, v := range tc.prior {
				st.values[k] = v
			}
			resps := make([]response, len(queries))
			resps[tc.query] = decode(t, `{"timeSeries":[`+join(tc.series)+`]}`)
			st.update(resps)
			if got, ok := st.values[tc.metric]; !ok || got != tc.want {
				t.Errorf("update(%s): %s = %v (%v), want %v", tc.name, tc.metric, got, ok, tc.want)
			}
		})
	}
}

// TestDecodeLiveShape decodes bodies shaped like the ones the live EU API
// returned on 2026-12-08: fractional millisecond times in meta (start, end,
// completeThrough), an extra dataScanned field, and no ingestion block for
// the errors dataset. Bucket timestamps were whole then, but are decoded as
// numbers in case they ever carry a fraction too.
func TestDecodeLiveShape(t *testing.T) {
	spans := `{"meta":{"dataset":"spans","start":1796768820000.0,"end":1796769480000.0,
		"ingestion":{"status":"healthy","delaySeconds":86.506839895,"completeThrough":1796769360024.636}},
		"timeSeries":[{"yAxis":"count()","meta":{"valueType":"integer","valueUnit":null,"interval":60000,"dataScanned":"full"},
		"values":[{"timestamp":1796769240000,"value":60.0,"incomplete":false},
		          {"timestamp":1796769300000.5,"value":2.0,"incomplete":true,"incompleteReason":"INGESTION_PENDING"}]}]}`
	errs := `{"meta":{"dataset":"errors","start":1796768840631.36,"end":1796769440631.36},
		"timeSeries":[{"yAxis":"count()","meta":{"valueType":"integer","valueUnit":null,"interval":60000},
		"values":[{"timestamp":1796769000000,"value":120,"incomplete":false}]}]}`

	var a, c response
	if err := json.Unmarshal([]byte(spans), &a); err != nil {
		t.Fatalf("decoding a live-shaped spans body: %v", err)
	}
	if err := json.Unmarshal([]byte(errs), &c); err != nil {
		t.Fatalf("decoding a live-shaped errors body: %v", err)
	}

	st := newState(false)
	st.update([]response{{}, a, c})
	if got, want := st.values["spans"], 1.0; got != want {
		t.Errorf("spans = %v, want %v (60 in a 60000ms bucket)", got, want)
	}
	if got, want := st.values["errors"], 2.0; got != want {
		t.Errorf("errors = %v, want %v (120 in a 60000ms bucket)", got, want)
	}
	if got, want := st.ingest, 86.506839895; got != want {
		t.Errorf("ingest delay = %v, want %v", got, want)
	}
}

func TestStaleAndIngest(t *testing.T) {
	st := newState(false)
	// Newest complete buckets end at 1120s (A), 1060s (B) and 1180s (C).
	resps := []response{
		decode(t, `{"timeSeries":[`+seriesJSON("count()", "", 60000, `{"timestamp":1060000,"value":1,"incomplete":false},{"timestamp":1120000,"value":1,"incomplete":true}`)+`],
			"meta":{"ingestion":{"status":"healthy","delaySeconds":40,"completeThrough":1120000}}}`),
		decode(t, `{"timeSeries":[`+seriesJSON("count()", "", 60000, `{"timestamp":1000000,"value":1,"incomplete":false}`)+`],
			"meta":{"ingestion":{"status":"healthy","delaySeconds":130.5}}}`),
		decode(t, `{"timeSeries":[`+seriesJSON("count()", "", 60000, `{"timestamp":1120000,"value":1,"incomplete":false}`)+`]}`),
	}
	st.update(resps)
	m := st.metrics(time.Unix(1200, 0))
	if got, want := m["stale_s"], 140.0; got != want {
		t.Errorf("stale_s = %v, want %v (now 1200 - oldest end 1060)", got, want)
	}
	if got, want := m["ingest_delay_s"], 130.5; got != want {
		t.Errorf("ingest_delay_s = %v, want %v", got, want)
	}

	// A later poll with nothing complete keeps the ends, so stale_s rises.
	empty := seriesJSON("count()", "", 60000, `{"timestamp":1180000,"value":1,"incomplete":true}`)
	st.update([]response{
		decode(t, `{"timeSeries":[`+empty+`]}`),
		decode(t, `{"timeSeries":[`+empty+`]}`),
		decode(t, `{"timeSeries":[`+empty+`]}`),
	})
	if got, want := st.metrics(time.Unix(1300, 0))["stale_s"], 240.0; got != want {
		t.Errorf("stale_s with stuck data = %v, want %v", got, want)
	}
}

func TestNextDelay(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	base := 30 * time.Second
	reset := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).Unix(), 10) }
	hdr := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return h
	}
	for _, tc := range []struct {
		name     string
		status   int
		h        http.Header
		failures int
		min, max time.Duration
	}{
		{"success", 200, hdr(), 0, base, base},
		{"success with plenty left", 200, hdr("X-Sentry-Rate-Limit-Remaining", "50", "X-Sentry-Rate-Limit-Reset", reset(2*time.Minute)), 0, base, base},
		{"success nearly limited waits for reset", 200, hdr("X-Sentry-Rate-Limit-Remaining", "2", "X-Sentry-Rate-Limit-Reset", reset(2*time.Minute)), 0, 2 * time.Minute, 2 * time.Minute},
		{"success nearly limited, reset sooner than base", 200, hdr("X-Sentry-Rate-Limit-Remaining", "1", "X-Sentry-Rate-Limit-Reset", reset(5*time.Second)), 0, base, base},
		{"429 waits for reset", 429, hdr("X-Sentry-Rate-Limit-Reset", reset(90*time.Second)), 0, 90 * time.Second, 90 * time.Second},
		{"429 reset capped at 5m", 429, hdr("X-Sentry-Rate-Limit-Reset", reset(time.Hour)), 0, 5 * time.Minute, 5 * time.Minute},
		{"429 without reset", 429, hdr(), 0, time.Minute, time.Minute},
		{"429 reset past", 429, hdr("X-Sentry-Rate-Limit-Reset", reset(-time.Minute)), 0, time.Minute, time.Minute},
		{"500 first failure", 500, hdr(), 0, base * 8 / 10, base * 12 / 10},
		{"503 backs off", 503, hdr(), 2, 4 * base * 8 / 10, 4 * base * 12 / 10},
		{"500 capped", 500, hdr(), 30, 5 * time.Minute * 8 / 10, 5 * time.Minute * 12 / 10},
		{"network error", 0, nil, 1, 2 * base * 8 / 10, 2 * base * 12 / 10},
		{"401 backs off without fast retry", 401, hdr(), 0, base, base},
		{"403 backs off", 403, hdr(), 3, 4 * time.Minute, 4 * time.Minute},
		{"404 capped", 404, hdr(), 100, 5 * time.Minute, 5 * time.Minute},
	} {
		for _, j := range []float64{0.8, 1, 1.2} {
			got := nextDelay(tc.status, tc.h, tc.failures, now, base, func() float64 { return j })
			if got < tc.min || got > tc.max {
				t.Errorf("nextDelay(%s, jitter %v) = %v, want %v..%v", tc.name, j, got, tc.min, tc.max)
			}
		}
	}
	// The real jitter stays within its bounds.
	for range 100 {
		if d := nextDelay(500, nil, 0, now, base, nil); d < base*8/10 || d > base*12/10 {
			t.Fatalf("nextDelay(500, default jitter) = %v, want within 20%% of %v", d, base)
		}
	}
}
