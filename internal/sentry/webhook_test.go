package sentry

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testSecret = "shh"

func sign(body string) string {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// fakeClock is a now func the test can move forward.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestHooks() (*webhooks, *fakeClock) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	return newWebhooks(testSecret, clock.now), clock
}

// deliver posts a signed webhook to h and returns the status.
func deliver(t *testing.T, h http.Handler, resource, requestID, body string) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
	r.Header.Set("Sentry-Hook-Resource", resource)
	r.Header.Set("Sentry-Hook-Signature", sign(body))
	if requestID != "" {
		r.Header.Set("Request-ID", requestID)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestWebhookSignature(t *testing.T) {
	body := `{"action":"created","data":{"issue":{}}}`
	for _, tc := range []struct {
		name string
		sig  string
		set  bool
		want int
	}{
		{name: "valid", sig: sign(body), set: true, want: http.StatusOK},
		{name: "upper-case hex", sig: strings.ToUpper(sign(body)), set: true, want: http.StatusOK},
		{name: "wrong", sig: sign(body + " "), set: true, want: http.StatusUnauthorized},
		{name: "not hex", sig: "zz", set: true, want: http.StatusUnauthorized},
		{name: "missing", want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHooks()
			r := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
			r.Header.Set("Sentry-Hook-Resource", "issue")
			if tc.set {
				r.Header.Set("Sentry-Hook-Signature", tc.sig)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Errorf("ServeHTTP(%s signature) = %d, want %d", tc.name, w.Code, tc.want)
			}
			got := h.flush(1)["issues_new"]
			if want := map[bool]float64{true: 1, false: 0}[tc.want == http.StatusOK]; got != want {
				t.Errorf("issues_new after %s signature = %v, want %v", tc.name, got, want)
			}
			if tc.want != http.StatusOK && strings.Contains(w.Body.String(), testSecret) {
				t.Errorf("response body %q leaks the secret", w.Body.String())
			}
		})
	}
}

func TestWebhookMethodAndPath(t *testing.T) {
	body := `{"action":"created","data":{"issue":{}}}`
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{method: http.MethodGet, path: "/webhook", want: http.StatusMethodNotAllowed},
		{method: http.MethodPut, path: "/webhook", want: http.StatusMethodNotAllowed},
		{method: http.MethodPost, path: "/other", want: http.StatusNotFound},
		{method: http.MethodPost, path: "/", want: http.StatusNotFound},
	} {
		h, _ := newTestHooks()
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(body))
		r.Header.Set("Sentry-Hook-Resource", "issue")
		r.Header.Set("Sentry-Hook-Signature", sign(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("ServeHTTP(%s %s) = %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
		if b := strings.TrimSpace(w.Body.String()); b != "" && b != http.StatusText(tc.want) {
			t.Errorf("ServeHTTP(%s %s) body = %q, want nothing beyond the status text", tc.method, tc.path, b)
		}
		if m := h.flush(1); len(m) != 0 {
			t.Errorf("ServeHTTP(%s %s) counted %v, want nothing", tc.method, tc.path, m)
		}
	}
}

func TestWebhookBodyLimit(t *testing.T) {
	h, _ := newTestHooks()
	pad := strings.Repeat(" ", 1<<20)
	body := `{"action":"created","data":{"issue":{}}}` + pad
	if got := deliver(t, h, "issue", "big", body); got != http.StatusRequestEntityTooLarge {
		t.Errorf("ServeHTTP(body over 1 MiB) = %d, want %d", got, http.StatusRequestEntityTooLarge)
	}
	if m := h.flush(1); len(m) != 0 {
		t.Errorf("ServeHTTP(body over 1 MiB) counted %v, want nothing", m)
	}
}

func TestWebhookDedupe(t *testing.T) {
	h, _ := newTestHooks()
	body := `{"action":"created","data":{"issue":{}}}`
	for i := 0; i < 2; i++ {
		if got := deliver(t, h, "issue", "req-1", body); got != http.StatusOK {
			t.Errorf("delivery %d = %d, want 200", i+1, got)
		}
	}
	deliver(t, h, "issue", "req-2", body)
	if got := h.flush(1)["issues_new"]; got != 2 {
		t.Errorf("issues_new after req-1 twice and req-2 = %v, want 2", got)
	}

	// The set is bounded: once 1024 newer ids have gone by, req-1 is
	// forgotten and counts again.
	for i := 0; i < 1024; i++ {
		deliver(t, h, "installation", fmt.Sprintf("other-%d", i), `{"action":"created"}`)
	}
	deliver(t, h, "issue", "req-1", body)
	if got := h.flush(1)["issues_new"]; got != 1 {
		t.Errorf("issues_new after req-1 aged out = %v, want 1", got)
	}
	if n := len(h.seen); n > 1024 {
		t.Errorf("dedupe set holds %d ids, want at most 1024", n)
	}
}

func TestIssueWebhooks(t *testing.T) {
	for _, tc := range []struct {
		action, substatus string
		want              string
	}{
		{action: "created", want: "issues_new"},
		{action: "unresolved", substatus: "regressed", want: "issues_regressed"},
		{action: "unresolved", substatus: "escalating", want: "issues_escalating"},
		{action: "unresolved", substatus: "ongoing"},
		{action: "resolved", want: "issues_resolved"},
		{action: "assigned"},
		{action: "archived"},
	} {
		h, _ := newTestHooks()
		body := fmt.Sprintf(`{"action":%q,"data":{"issue":{"substatus":%q,"project":{"id":"1","slug":"web"}}}}`, tc.action, tc.substatus)
		if got := deliver(t, h, "issue", "", body); got != http.StatusOK {
			t.Errorf("issue %s/%s = %d, want 200", tc.action, tc.substatus, got)
		}
		got := h.flush(1)
		want := map[string]float64{}
		if tc.want != "" {
			want[tc.want] = 1
		}
		if !equal(got, want) {
			t.Errorf("issue %s/%s flush = %v, want %v", tc.action, tc.substatus, got, want)
		}
	}
}

func TestErrorWebhooks(t *testing.T) {
	for _, tc := range []struct {
		level string
		want  map[string]float64
	}{
		{level: "fatal", want: map[string]float64{"error_events": 1, "error_events_fatal": 1}},
		{level: "error", want: map[string]float64{"error_events": 1, "error_events_error": 1}},
		{level: "warning", want: map[string]float64{"error_events": 1, "error_events_warning": 1}},
		{level: "info", want: map[string]float64{"error_events": 1, "error_events_info": 1}},
		{level: "debug", want: map[string]float64{"error_events": 1, "error_events_debug": 1}},
		{level: "sample", want: map[string]float64{"error_events": 1}},
		{level: "", want: map[string]float64{"error_events": 1}},
	} {
		h, _ := newTestHooks()
		body := fmt.Sprintf(`{"action":"created","data":{"error":{"level":%q,"project":7}}}`, tc.level)
		if got := deliver(t, h, "error", "", body); got != http.StatusOK {
			t.Errorf("error level %q = %d, want 200", tc.level, got)
		}
		if got := h.flush(1); !equal(got, tc.want) {
			t.Errorf("error level %q flush = %v, want %v", tc.level, got, tc.want)
		}
	}
}

func TestEventAlertWebhook(t *testing.T) {
	h, _ := newTestHooks()
	deliver(t, h, "event_alert", "", `{"action":"triggered","data":{"event":{"level":"error"}}}`)
	if got, want := h.flush(1), map[string]float64{"event_alerts": 1}; !equal(got, want) {
		t.Errorf("event_alert triggered flush = %v, want %v", got, want)
	}
}

func TestUnknownResource(t *testing.T) {
	for _, resource := range []string{"installation", "comment", "seer", ""} {
		h, _ := newTestHooks()
		if got := deliver(t, h, resource, "", `{"action":"created","data":{}}`); got != http.StatusOK {
			t.Errorf("resource %q = %d, want 200", resource, got)
		}
		if got := h.flush(1); len(got) != 0 {
			t.Errorf("resource %q flush = %v, want nothing", resource, got)
		}
		if got, want := h.levels(), map[string]float64{"alerts_critical": 0, "alerts_warning": 0}; !equal(got, want) {
			t.Errorf("resource %q levels = %v, want %v", resource, got, want)
		}
	}
}

func TestMetricAlertLevels(t *testing.T) {
	h, clock := newTestHooks()
	alert := func(action string, id any) {
		t.Helper()
		idJSON := fmt.Sprintf("%v", id)
		if s, ok := id.(string); ok {
			idJSON = fmt.Sprintf("%q", s)
		}
		body := fmt.Sprintf(`{"action":%q,"data":{"metric_alert":{"id":%s}}}`, action, idJSON)
		if got := deliver(t, h, "metric_alert", "", body); got != http.StatusOK {
			t.Errorf("metric_alert %s = %d, want 200", action, got)
		}
	}
	check := func(step string, critical, warning float64) {
		t.Helper()
		want := map[string]float64{"alerts_critical": critical, "alerts_warning": warning}
		if got := h.levels(); !equal(got, want) {
			t.Errorf("levels() after %s = %v, want %v", step, got, want)
		}
	}

	alert("critical", "4")
	check("critical on 4", 1, 0)
	alert("warning", "4")
	check("warning on 4", 0, 1)
	alert("resolved", "4")
	check("resolved on 4", 0, 0)
	alert("critical", "4")
	alert("critical", 4) // the same id as a number
	check("critical on 4 twice", 1, 0)
	alert("warning", "5")
	check("warning on 5", 1, 1)

	clock.t = clock.t.Add(5 * time.Hour)
	alert("critical", "4") // refreshes 4; 5 is left to age
	clock.t = clock.t.Add(time.Hour + time.Second)
	check("6h after 5 was last seen", 1, 0)
	clock.t = clock.t.Add(5 * time.Hour)
	check("6h after 4 was last seen", 0, 0)

	// Alert levels are not rates, so a flush leaves them alone.
	alert("critical", "9")
	h.flush(1)
	check("a flush", 1, 0)
}

func TestWebhookFlushRates(t *testing.T) {
	h, _ := newTestHooks()
	body := `{"action":"created","data":{"issue":{}}}`
	for i := 0; i < 4; i++ {
		deliver(t, h, "issue", "", body)
	}
	deliver(t, h, "error", "", `{"action":"created","data":{"error":{"level":"error"}}}`)

	got := h.flush(2)
	want := map[string]float64{"issues_new": 2, "error_events": 0.5, "error_events_error": 0.5}
	if !equal(got, want) {
		t.Errorf("flush(2) = %v, want %v", got, want)
	}
	if got := h.flush(1); len(got) != 0 {
		t.Errorf("flush(1) after a flush = %v, want nothing", got)
	}
}

func TestRunServesWebhooksIntoTicks(t *testing.T) {
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(goodBody(r)))
	}))
	defer rest.Close()

	src := testSource(rest)
	src.Listen = "127.0.0.1:0"
	src.secret = testSecret
	addrs := make(chan net.Addr, 1)
	src.listening = func(a net.Addr) { addrs <- a }

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticks := make(chan map[string]float64)
	done := make(chan error, 1)
	go func() {
		done <- src.Run(ctx, func(_ int64, m map[string]float64) {
			select {
			case ticks <- m:
			case <-ctx.Done():
			}
		})
	}()

	var addr net.Addr
	select {
	case addr = <-addrs:
	case <-ctx.Done():
		t.Fatal("Run never listened")
	}
	first := <-ticks
	if v, ok := first["alerts_critical"]; !ok || v != 0 {
		t.Errorf("first tick alerts_critical = %v (%v), want 0", v, ok)
	}

	body := `{"action":"created","data":{"issue":{"substatus":"new"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr.String()+"/webhook", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sentry-Hook-Resource", "issue")
	req.Header.Set("Sentry-Hook-Signature", sign(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /webhook = %d, want 200", resp.StatusCode)
	}

	var m map[string]float64
	for m == nil || m["issues_new"] == 0 {
		select {
		case m = <-ticks:
		case <-ctx.Done():
			t.Fatal("no tick carried issues_new")
		}
	}
	for _, k := range []string{"transactions", "spans", "errors", "p95_ms", "alerts_critical", "alerts_warning"} {
		if _, ok := m[k]; !ok {
			t.Errorf("tick %v lacks %s", m, k)
		}
	}
	if m["alerts_critical"] != 0 || m["transactions"] != 2 {
		t.Errorf("tick = %v, want alerts_critical=0 transactions=2", m)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after ctx ended")
	}
	if _, err := net.Dial("tcp", addr.String()); err == nil {
		t.Errorf("webhook server still listening on %s after Run returned", addr)
	}
}

func TestRunWithoutListenHasNoAlertLevels(t *testing.T) {
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(goodBody(r)))
	}))
	defer rest.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticks := make(chan map[string]float64)
	go testSource(rest).Run(ctx, func(_ int64, m map[string]float64) {
		select {
		case ticks <- m:
		case <-ctx.Done():
		}
	})
	m := <-ticks
	if _, ok := m["alerts_critical"]; ok {
		t.Errorf("tick without listen= = %v, want no alert levels", m)
	}
}

func TestRunBindErrorReturns(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("polled %s before the bind error", r.URL)
	}))
	defer rest.Close()

	src := testSource(rest)
	src.Listen = l.Addr().String()
	src.secret = testSecret
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = src.Run(ctx, func(int64, map[string]float64) { t.Error("emitted a tick") })
	if err == nil || ctx.Err() != nil {
		t.Errorf("Run on a taken address = %v, want a bind error before ctx ended", err)
	}
}

func equal(a, b map[string]float64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// Webhooks that arrive while startup is still retrying are spread over the
// time since the listener opened, not over the first tick alone.
func TestRunSpreadsStartupWebhooksOverStartup(t *testing.T) {
	var clock atomic.Int64
	clock.Store(1000)
	addrs := make(chan net.Addr, 1)
	var calls atomic.Int32
	const delivered = 10
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			w.Write([]byte(goodBody(r)))
			return
		}
		// The first poll fails after 100s, and webhooks come in meanwhile.
		addr := <-addrs
		body := `{"action":"created","data":{"issue":{"substatus":"new"}}}`
		for range delivered {
			req, err := http.NewRequest(http.MethodPost, "http://"+addr.String()+"/webhook", strings.NewReader(body))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Sentry-Hook-Resource", "issue")
			req.Header.Set("Sentry-Hook-Signature", sign(body))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
		}
		clock.Store(1100)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer rest.Close()

	src := testSource(rest)
	src.Listen = "127.0.0.1:0"
	src.secret = testSecret
	src.listening = func(a net.Addr) { addrs <- a }
	src.now = func() time.Time { return time.Unix(clock.Load(), 0) }

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticks := make(chan map[string]float64)
	go src.Run(ctx, func(_ int64, m map[string]float64) {
		select {
		case ticks <- m:
		case <-ctx.Done():
		}
	})

	var m map[string]float64
	for m == nil || m["issues_new"] == 0 {
		select {
		case m = <-ticks:
		case <-ctx.Done():
			t.Fatal("no tick carried issues_new")
		}
	}
	if got, want := m["issues_new"], float64(delivered)/100; got != want {
		t.Errorf("issues_new = %v, want %v (%d webhooks over 100s of startup)", got, want, delivered)
	}
}

// An error event counts as unhandled when any of its exceptions has a
// mechanism with handled false. The bodies follow the example in Sentry's
// error webhook docs.
func TestUnhandledErrorWebhooks(t *testing.T) {
	const tags = `"tags":[["browser","Chrome 75.0.3770"],["level","error"]]`
	for _, tc := range []struct {
		name      string
		exception string
		tags      string
		unhandled bool
	}{
		{name: "handled false", exception: `{"values":[{"type":"ReferenceError","value":"blooopy is not defined","mechanism":{"type":"onerror","handled":false}}]}`, tags: tags, unhandled: true},
		{name: "handled true", exception: `{"values":[{"type":"ReferenceError","mechanism":{"type":"generic","handled":true}}]}`, tags: tags},
		{name: "no exception", exception: `null`, tags: tags},
		{name: "no mechanism", exception: `{"values":[{"type":"ReferenceError"}]}`, tags: tags},
		{name: "one of two unhandled", exception: `{"values":[{"mechanism":{"handled":true}},{"mechanism":{"handled":false}}]}`, tags: tags, unhandled: true},
		{name: "tags as objects", exception: `{"values":[{"mechanism":{"handled":false}}]}`, tags: `"tags":[{"key":"level","value":"error"}]`, unhandled: true},
	} {
		h, _ := newTestHooks()
		body := fmt.Sprintf(`{"action":"created","data":{"error":{"title":"ReferenceError: blooopy is not defined","level":"error","project":7,"exception":%s,%s}}}`, tc.exception, tc.tags)
		if got := deliver(t, h, "error", "", body); got != http.StatusOK {
			t.Errorf("%s: error webhook = %d, want 200", tc.name, got)
		}
		want := map[string]float64{"error_events": 1, "error_events_error": 1}
		if tc.unhandled {
			want["error_events_unhandled"] = 1
		}
		if got := h.flush(1); !equal(got, want) {
			t.Errorf("%s: flush = %v, want %v", tc.name, got, want)
		}
	}
}

// Uptime and cron monitors raise issues in the outage category. They
// count apart from other issues, so a downtime isn't also heard as a new
// bug.
func TestOutageIssueWebhooks(t *testing.T) {
	const uptime, cron = "uptime_domain_failure", "monitor_check_in_failure"
	for _, tc := range []struct {
		issueType, action, substatus string
		want                         string
	}{
		{issueType: uptime, action: "created", substatus: "new", want: "uptime_failures"},
		{issueType: uptime, action: "unresolved", substatus: "regressed", want: "uptime_failures"},
		{issueType: uptime, action: "resolved", want: "uptime_recoveries"},
		{issueType: uptime, action: "unresolved", substatus: "ongoing"},
		{issueType: uptime, action: "unresolved", substatus: "escalating"},
		{issueType: uptime, action: "assigned"},
		{issueType: cron, action: "created", substatus: "new", want: "cron_failures"},
		{issueType: cron, action: "unresolved", substatus: "regressed", want: "cron_failures"},
		{issueType: cron, action: "resolved"},
		{issueType: cron, action: "assigned"},
		{issueType: "some_future_outage", action: "created"},
	} {
		h, _ := newTestHooks()
		body := fmt.Sprintf(`{"action":%q,"data":{"issue":{"id":"1170820242","title":"Downtime detected for https://example.com","issueCategory":"outage","issueType":%q,"substatus":%q,"project":{"id":"1","slug":"web"}}}}`,
			tc.action, tc.issueType, tc.substatus)
		if got := deliver(t, h, "issue", "", body); got != http.StatusOK {
			t.Errorf("%s %s/%s = %d, want 200", tc.issueType, tc.action, tc.substatus, got)
		}
		want := map[string]float64{}
		if tc.want != "" {
			want[tc.want] = 1
		}
		if got := h.flush(1); !equal(got, want) {
			t.Errorf("%s %s/%s flush = %v, want %v", tc.issueType, tc.action, tc.substatus, got, want)
		}
	}

	// An issue in the error category still counts as before.
	h, _ := newTestHooks()
	deliver(t, h, "issue", "", `{"action":"created","data":{"issue":{"issueCategory":"error","issueType":"error","substatus":"new"}}}`)
	if got, want := h.flush(1), map[string]float64{"issues_new": 1}; !equal(got, want) {
		t.Errorf("error-category issue created flush = %v, want %v", got, want)
	}
}

func TestScheduledCommandErrorWebhook(t *testing.T) {
	h, _ := newTestHooks()
	body := `{"action":"created","data":{"error":{"title":"Exception: Scheduled command ['/usr/bin/php8.4' 'artisan' hubspot:check-connection] failed with exit code [1].","level":"error","project":7}}}`
	if got := deliver(t, h, "error", "", body); got != http.StatusOK {
		t.Fatalf("error webhook = %d, want 200", got)
	}
	want := map[string]float64{"error_events": 1, "error_events_error": 1, "cron_failures": 1}
	if got := h.flush(1); !equal(got, want) {
		t.Errorf("flush = %v, want %v", got, want)
	}
}
