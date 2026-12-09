package betterstack

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

const testSecret = "0123456789abcdef-webhook"

func TestOpenListenNeedsSecret(t *testing.T) {
	t.Setenv("BETTERSTACK_API_TOKEN", "tok")
	t.Setenv("BETTERSTACK_WEBHOOK_SECRET", "")
	_, err := open(parse(t, "betterstack:listen=127.0.0.1:8788"), source.Env{})
	if err == nil || !strings.Contains(err.Error(), "BETTERSTACK_WEBHOOK_SECRET") {
		t.Fatalf("open(listen=) without a secret: %v", err)
	}

	t.Setenv("BETTERSTACK_WEBHOOK_SECRET", testSecret)
	src, err := open(parse(t, "betterstack:listen=127.0.0.1:8788"), source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	s := src.(*Source)
	if s.Listen != "127.0.0.1:8788" || s.Secret != testSecret {
		t.Errorf("listen = %q, secret set = %v", s.Listen, s.Secret == testSecret)
	}

	// Without listen= the secret isn't needed or used.
	t.Setenv("BETTERSTACK_WEBHOOK_SECRET", "")
	if _, err := open(parse(t, "betterstack"), source.Env{}); err != nil {
		t.Errorf("open without listen=: %v", err)
	}
}

func TestOpenRejectsShortSecret(t *testing.T) {
	t.Setenv("BETTERSTACK_API_TOKEN", "tok")
	t.Setenv("BETTERSTACK_WEBHOOK_SECRET", "fifteen-bytes!!")
	_, err := open(parse(t, "betterstack:listen=:8788"), source.Env{})
	if err == nil || !strings.Contains(err.Error(), "16") {
		t.Fatalf("open with a 15-byte secret: %v", err)
	}
	if strings.Contains(err.Error(), "fifteen-bytes") {
		t.Errorf("error %q shows the secret", err)
	}
}

func TestSpecStringOmitsSecret(t *testing.T) {
	t.Setenv("BETTERSTACK_API_TOKEN", "sekrit-token")
	t.Setenv("BETTERSTACK_WEBHOOK_SECRET", testSecret)
	sp := parse(t, "betterstack:listen=:8788,team=t1")
	src, err := open(sp, source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{sp.String(), fmt.Sprint(src), fmt.Sprintf("%+v", src), fmt.Sprintf("%v", src)} {
		if strings.Contains(s, testSecret) || strings.Contains(s, "sekrit") {
			t.Errorf("%q shows a secret", s)
		}
	}
}

func testHooks() (*webhooks, *state) {
	st := newState()
	st.apply(result(nil, nil), t0)
	return newWebhooks(testSecret, st, func() time.Time { return t0 }, false), st
}

func withHeader(r *http.Request) { r.Header.Set("X-Soundscape-Secret", testSecret) }

func deliver(h http.Handler, body string, auth func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if auth != nil {
		auth(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func hook(event, id string) string {
	return fmt.Sprintf(`{"event":%q,"data":{"id":%q,"type":"incident","attributes":{"status":"x"}}}`, event, id)
}

func mustDeliver(t *testing.T, h http.Handler, body string) {
	t.Helper()
	if w := deliver(h, body, withHeader); w.Code != http.StatusNoContent {
		t.Fatalf("delivering %s: %d", body, w.Code)
	}
}

func TestWebhookRejectsWrongSecret401(t *testing.T) {
	h, st := testHooks()
	for name, auth := range map[string]func(*http.Request){
		"none":           nil,
		"wrong header":   func(r *http.Request) { r.Header.Set("X-Soundscape-Secret", testSecret+"x") },
		"short header":   func(r *http.Request) { r.Header.Set("X-Soundscape-Secret", testSecret[:8]) },
		"wrong password": func(r *http.Request) { r.SetBasicAuth("u", "nope") },
		"secret as user": func(r *http.Request) { r.SetBasicAuth(testSecret, "") },
	} {
		if w := deliver(h, hook("started", "1"), auth); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, w.Code)
		}
	}
	// The secret in the path isn't accepted either.
	r := httptest.NewRequest(http.MethodPost, "/"+testSecret, strings.NewReader(hook("started", "1")))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("secret in path: %d, want 401", w.Code)
	}
	if m := st.snapshot(t0, 1); m["incidents_open"] != 0 || m["webhooks_received"] != 0 || m["incidents_started"] != 0 {
		t.Errorf("refused deliveries changed state: %v", m)
	}
}

func TestWebhookAcceptsHeaderSecret(t *testing.T) {
	h, st := testHooks()
	if w := deliver(h, hook("started", "1"), withHeader); w.Code != http.StatusNoContent {
		t.Fatalf("code %d, want 204", w.Code)
	}
	if m := st.snapshot(t0, 1); m["incidents_started"] != 1 || m["webhooks_received"] != 1 {
		t.Errorf("after a delivery: %v", m)
	}
}

func TestWebhookAcceptsBasicAuthPassword(t *testing.T) {
	h, st := testHooks()
	w := deliver(h, hook("started", "1"), func(r *http.Request) { r.SetBasicAuth("anyone", testSecret) })
	if w.Code != http.StatusNoContent {
		t.Fatalf("code %d, want 204", w.Code)
	}
	if m := st.snapshot(t0, 1); m["incidents_started"] != 1 {
		t.Errorf("after a delivery: %v", m)
	}
}

func TestWebhookRejectsNonPost405(t *testing.T) {
	h, _ := testHooks()
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		r := httptest.NewRequest(method, "/", nil)
		withHeader(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d, want 405", method, w.Code)
		}
	}
}

func TestWebhookBodyLimit413(t *testing.T) {
	h, st := testHooks()
	big := `{"event":"started","data":{"id":"1"},"pad":"` + strings.Repeat("x", 256<<10) + `"}`
	if w := deliver(h, big, withHeader); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("code %d, want 413", w.Code)
	}
	if m := st.snapshot(t0, 1); m["incidents_open"] != 0 {
		t.Errorf("an oversized body changed state: %v", m)
	}
	// Just under the limit is fine.
	ok := `{"event":"started","data":{"id":"1"},"pad":"` + strings.Repeat("x", 200<<10) + `"}`
	if w := deliver(h, ok, withHeader); w.Code != http.StatusNoContent {
		t.Errorf("200 KiB body: %d, want 204", w.Code)
	}
}

func TestWebhookIgnoresUnknownAndMalformed204(t *testing.T) {
	h, st := testHooks()
	for _, body := range []string{
		hook("comment", "1"),
		`{"event":"monitor_change","data":{"id":"77","type":"monitor","attributes":{"status":"down"}}}`,
		`{"data":{"id":"77","type":"monitor","attributes":{"status":"down"}}}`,
		`{not json`,
		``,
		`[1,2,3]`,
		`{"event":"started"}`,
		`{"event":"started","data":{"id":""}}`,
	} {
		if w := deliver(h, body, withHeader); w.Code != http.StatusNoContent {
			t.Errorf("%q: %d, want 204", body, w.Code)
		}
	}
	m := st.snapshot(t0, 1)
	if m["incidents_open"] != 0 || m["incidents_started"] != 0 || m["incidents_resolved"] != 0 {
		t.Errorf("ignored deliveries changed state: %v", m)
	}
	if m["webhooks_received"] != 8 {
		t.Errorf("webhooks_received = %v, want 8 (authenticated, even if ignored)", m["webhooks_received"])
	}
}

func TestWebhookFallsBackToAttributesStatus(t *testing.T) {
	h, st := testHooks()
	status := func(id, s string) string {
		return fmt.Sprintf(`{"data":{"id":%q,"type":"incident","attributes":{"status":%q}}}`, id, s)
	}
	mustDeliver(t, h, status("5", "Started"))
	checkEvents(t, st, "started", map[string]float64{"incidents_started": 1})
	mustDeliver(t, h, status("5", "Acknowledged"))
	checkEvents(t, st, "acknowledged", map[string]float64{"incidents_acknowledged": 1})
	mustDeliver(t, h, status("5", "Resolved"))
	checkEvents(t, st, "resolved", map[string]float64{"incidents_resolved": 1})
	// A numeric id works too.
	mustDeliver(t, h, `{"data":{"id":6,"attributes":{"status":"Started"}}}`)
	checkEvents(t, st, "numeric id", map[string]float64{"incidents_started": 1})
}

func TestWebhookUpdatesOpenLevelsImmediately(t *testing.T) {
	h, st := testHooks()
	open := func(when string, all, unack, ack float64) {
		t.Helper()
		m := st.snapshot(t0, 1)
		if m["incidents_open"] != all || m["incidents_open_unacknowledged"] != unack || m["incidents_open_acknowledged"] != ack {
			t.Errorf("%s: open %v, unacknowledged %v, acknowledged %v; want %v, %v, %v",
				when, m["incidents_open"], m["incidents_open_unacknowledged"], m["incidents_open_acknowledged"], all, unack, ack)
		}
	}
	mustDeliver(t, h, hook("started", "1"))
	mustDeliver(t, h, hook("started", "2"))
	open("started", 2, 2, 0)
	mustDeliver(t, h, hook("acknowledged", "1"))
	open("acknowledged", 2, 1, 1)
	mustDeliver(t, h, hook("resolved", "1"))
	open("resolved", 1, 1, 0)
	mustDeliver(t, h, hook("reopened", "1"))
	open("reopened", 2, 2, 0)
}

func TestWebhookDuplicateDeliveryCountsOnce(t *testing.T) {
	h, st := testHooks()
	for range 3 {
		mustDeliver(t, h, hook("started", "1"))
		mustDeliver(t, h, hook("acknowledged", "1"))
	}
	m := st.snapshot(t0, 1)
	if m["incidents_started"] != 1 || m["incidents_acknowledged"] != 1 || m["webhooks_received"] != 6 {
		t.Errorf("after duplicates: %v", m)
	}
	for range 2 {
		mustDeliver(t, h, hook("resolved", "1"))
	}
	checkEvents(t, st, "resolved twice", map[string]float64{"incidents_resolved": 1})
}

func TestWebhookThenPollCountsOnce(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, hook("started", "1"))
	mustDeliver(t, h, hook("acknowledged", "1"))
	checkEvents(t, st, "webhooks", map[string]float64{"incidents_started": 1, "incidents_acknowledged": 1})

	st.apply(result([]incident{{id: "1", status: "Acknowledged", acknowledgedAt: t0}}, nil), t0.Add(30*time.Second))
	checkEvents(t, st, "poll after", nil)

	mustDeliver(t, h, hook("resolved", "1"))
	checkEvents(t, st, "resolve webhook", map[string]float64{"incidents_resolved": 1})
	st.apply(result(nil, []incident{resolvedAt("1", t0.Add(40*time.Second))}), t0.Add(60*time.Second))
	checkEvents(t, st, "poll after resolve", nil)
	if m := st.snapshot(t0, 1); m["incidents_open"] != 0 {
		t.Errorf("incidents_open = %v", m["incidents_open"])
	}
}

func TestPollThenWebhookCountsOnce(t *testing.T) {
	h, st := testHooks()
	st.apply(result([]incident{{id: "1", status: "Acknowledged", acknowledgedAt: t0}}, nil), t0.Add(30*time.Second))
	checkEvents(t, st, "poll", map[string]float64{"incidents_started": 1, "incidents_acknowledged": 1})

	mustDeliver(t, h, hook("started", "1"))
	mustDeliver(t, h, hook("acknowledged", "1"))
	checkEvents(t, st, "webhooks after", nil)
	if m := st.snapshot(t0, 1); m["incidents_open_acknowledged"] != 1 {
		t.Errorf("a late started webhook undid the acknowledgement: %v", m)
	}

	st.apply(result(nil, []incident{resolvedAt("1", t0.Add(40*time.Second))}), t0.Add(60*time.Second))
	checkEvents(t, st, "poll resolve", map[string]float64{"incidents_resolved": 1})
	mustDeliver(t, h, hook("resolved", "1"))
	checkEvents(t, st, "webhook after resolve", nil)
}

func TestWebhookReopenedAllowsSecondResolve(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, hook("started", "1"))
	mustDeliver(t, h, hook("resolved", "1"))
	checkEvents(t, st, "first", map[string]float64{"incidents_started": 1, "incidents_resolved": 1})
	mustDeliver(t, h, hook("reopened", "1"))
	mustDeliver(t, h, hook("reopened", "1"))
	checkEvents(t, st, "reopen", map[string]float64{"incidents_reopened": 1})
	mustDeliver(t, h, hook("acknowledged", "1"))
	mustDeliver(t, h, hook("resolved", "1"))
	checkEvents(t, st, "second", map[string]float64{"incidents_acknowledged": 1, "incidents_resolved": 1})

	// The poll that follows sees nothing new.
	st.apply(result(nil, []incident{resolvedAt("1", t0.Add(time.Minute))}), t0.Add(2*time.Minute))
	checkEvents(t, st, "poll", nil)
}

// A poll fetched before a resolve webhook, but applied after it, mustn't
// bring the incident back or count it as reopened.
func TestStalePollDoesNotUndoWebhook(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, hook("started", "1"))
	mustDeliver(t, h, hook("resolved", "1"))
	checkEvents(t, st, "webhooks", map[string]float64{"incidents_started": 1, "incidents_resolved": 1})
	r := result([]incident{inc("1", "Started")}, nil)
	r.began = t0.Add(-time.Second)
	st.apply(r, t0.Add(time.Second))
	checkEvents(t, st, "stale poll", nil)
	if m := st.snapshot(t0, 1); m["incidents_open"] != 0 {
		t.Errorf("incidents_open = %v, want 0", m["incidents_open"])
	}

	// And one that missed a webhook's start keeps the incident open.
	mustDeliver(t, h, hook("started", "2"))
	r = result(nil, nil)
	r.began = t0.Add(-time.Second)
	st.apply(r, t0.Add(time.Second))
	if m := st.snapshot(t0, 1); m["incidents_open"] != 1 {
		t.Errorf("incidents_open = %v, want 1", m["incidents_open"])
	}
}

func TestRunReturnsBindError(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	_, c := newFake(t)
	src := testSource(c)
	src.Listen, src.Secret = taken.Addr().String(), testSecret
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = src.Run(ctx, func(int64, map[string]float64) {})
	if err == nil {
		t.Fatal("Run carried on with the address taken")
	}
	if strings.Contains(err.Error(), testSecret) {
		t.Errorf("error %q shows the secret", err)
	}
}

func TestRunServesWebhookIntoTicks(t *testing.T) {
	_, c := newFake(t)
	src := testSource(c)
	src.Listen, src.Secret = "127.0.0.1:0", testSecret
	src.sleep = func(ctx context.Context, d time.Duration) bool { <-ctx.Done(); return false }
	addrc := make(chan net.Addr, 1)
	var bound string
	src.listening = func(a net.Addr) { bound = a.String(); addrc <- a }

	errc := make(chan error, 1)
	go func() {
		select {
		case a := <-addrc:
			req, _ := http.NewRequest(http.MethodPost, "http://"+a.String()+"/", strings.NewReader(hook("started", "42")))
			req.SetBasicAuth("soundscape", testSecret)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errc <- err
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				errc <- fmt.Errorf("status %d", resp.StatusCode)
				return
			}
			errc <- nil
		case <-time.After(5 * time.Second):
			errc <- fmt.Errorf("never listened")
		}
	}()

	var started, received float64
	ticks := collect(t, src, func(ts []map[string]float64) bool {
		m := ts[len(ts)-1]
		started += m["incidents_started"]
		received += m["webhooks_received"]
		return m["incidents_open"] == 1 && started > 0 && received > 0
	})
	if err := <-errc; err != nil {
		t.Fatalf("delivering: %v", err)
	}
	if last := ticks[len(ticks)-1]; last["incidents_open_unacknowledged"] != 1 {
		t.Errorf("last tick = %v", last)
	}

	// The server is shut down once Run returns.
	if conn, err := net.DialTimeout("tcp", bound, time.Second); err == nil {
		conn.Close()
		t.Errorf("%s still accepts connections after Run returned", bound)
	}
}
