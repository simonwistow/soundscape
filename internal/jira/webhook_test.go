package jira

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testHooks(secret string) (*webhooks, *state) {
	st := seeded()
	return newWebhooks(secret, st, func() time.Time { return t0.Add(time.Minute) }, false), st
}

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// deliver posts body to h, signed with secret unless it's empty, and
// with id as the webhook identifier unless that's empty.
func deliver(h http.Handler, body, secret, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if secret != "" {
		r.Header.Set("X-Hub-Signature", sign(secret, body))
	}
	if id != "" {
		r.Header.Set("X-Atlassian-Webhook-Identifier", id)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func mustDeliver(t *testing.T, h http.Handler, body, id string) {
	t.Helper()
	if w := deliver(h, body, testSecret, id); w.Code != http.StatusOK {
		t.Fatalf("delivering %s: %d", body, w.Code)
	}
}

func issueUpdated(historyID string, item string) string {
	return fmt.Sprintf(`{"timestamp":1765274400000,"webhookEvent":"jira:issue_updated","issue_event_type_name":"issue_generic","issue":{"id":"10001","key":"OPS-1"},"changelog":{"id":%q,"items":[%s]}}`, historyID, item)
}

const statusItem = `{"field":"status","fieldtype":"jira","from":"1","fromString":"Open","to":"3","toString":"In Progress"}`

// Atlassian's own example: secret, payload and signature.
func TestSignatureTestVector(t *testing.T) {
	h := newWebhooks("It's a Secret to Everybody", newState(), nil, false)
	if !h.signed([]byte("Hello World!"), "sha256=a4771c39fbe90f317c7824e83ddef3caae9cb3d976c214ace1f2937e133263c9") {
		t.Error("Atlassian's test vector doesn't verify")
	}
	if h.signed([]byte("Hello World?"), "sha256=a4771c39fbe90f317c7824e83ddef3caae9cb3d976c214ace1f2937e133263c9") {
		t.Error("a tampered body verifies")
	}
	if h.signed([]byte("Hello World!"), "sha1=a4771c39fbe90f317c7824e83ddef3caae9cb3d976c214ace1f2937e133263c9") {
		t.Error("another method verifies")
	}
}

func TestWebhookRejectsBadSignature401(t *testing.T) {
	h, st := testHooks(testSecret)
	body := issueUpdated("100", statusItem)
	for name, sig := range map[string]string{
		"tampered":   sign(testSecret, body+" "),
		"other key":  sign("another secret of 16+ bytes", body),
		"not hex":    "sha256=zz",
		"no method":  strings.TrimPrefix(sign(testSecret, body), "sha256="),
		"unsigned":   "",
		"empty hash": "sha256=",
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		if sig != "" {
			r.Header.Set("X-Hub-Signature", sig)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, w.Code)
		}
	}
	if m := st.snapshot(t0.Add(time.Minute), 1); m["issues_transitioned"] != 0 || m["webhooks_received"] != 0 {
		t.Errorf("a refused delivery counted: %v", m)
	}
}

func TestWebhookCountsIssueEvents(t *testing.T) {
	h, st := testHooks(testSecret)
	mustDeliver(t, h, issueUpdated("100", statusItem), "a")
	mustDeliver(t, h, issueUpdated("101", `{"field":"resolution","from":null,"fromString":null,"to":"10000","toString":"Done"}`), "b")
	mustDeliver(t, h, issueUpdated("102", `{"field":"resolution","from":"10000","fromString":"Done","to":null,"toString":null}`), "c")
	mustDeliver(t, h, `{"webhookEvent":"jira:issue_created","issue":{"id":"10002","key":"OPS-2"}}`, "d")
	mustDeliver(t, h, `{"webhookEvent":"comment_created","issue":{"id":"10001","key":"OPS-1"},"comment":{"id":"500","created":"2026-12-09T10:00:30.000+0000"}}`, "e")
	m := st.snapshot(t0.Add(time.Minute), 1)
	for k, want := range map[string]float64{"issues_transitioned": 1, "issues_resolved": 1, "issues_reopened": 1, "issues_created": 1, "issues_commented": 1, "webhooks_received": 5} {
		if m[k] != want {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
}

// Jira sends jira:issue_updated as well as comment_created for a
// comment; only comment_created counts.
func TestWebhookCountsACommentOnce(t *testing.T) {
	h, st := testHooks(testSecret)
	mustDeliver(t, h, `{"webhookEvent":"comment_created","issue":{"id":"10001"},"comment":{"id":"500"}}`, "a")
	mustDeliver(t, h, `{"webhookEvent":"jira:issue_updated","issue_event_type_name":"issue_commented","issue":{"id":"10001"},"comment":{"id":"500"}}`, "b")
	if m := st.snapshot(t0.Add(time.Minute), 1); m["issues_commented"] != 1 {
		t.Errorf("issues_commented = %v, want 1", m["issues_commented"])
	}
}

// Jira retries a delivery with the same identifier.
func TestWebhookRetryCountsOnce(t *testing.T) {
	h, st := testHooks(testSecret)
	mustDeliver(t, h, issueUpdated("100", statusItem), "same")
	mustDeliver(t, h, issueUpdated("100", statusItem), "same")
	// A second webhook for the same change, under its own identifier.
	mustDeliver(t, h, issueUpdated("100", statusItem), "other")
	if m := st.snapshot(t0.Add(time.Minute), 1); m["issues_transitioned"] != 1 {
		t.Errorf("issues_transitioned = %v, want 1", m["issues_transitioned"])
	}
}

func TestWebhookLimits(t *testing.T) {
	h, _ := testHooks(testSecret)
	big := `{"webhookEvent":"x","pad":"` + strings.Repeat("a", maxWebhookBody) + `"}`
	if w := deliver(h, big, testSecret, ""); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over 1 MiB: %d, want 413", w.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodPost {
		t.Errorf("GET: %d, Allow %q", w.Code, w.Header().Get("Allow"))
	}
	for _, body := range []string{`not json`, `{"webhookEvent":"jira:version_released"}`, `[]`} {
		if w := deliver(h, body, testSecret, ""); w.Code != http.StatusOK {
			t.Errorf("%s: %d, want 200", body, w.Code)
		}
	}
}

// With listen= the issue rates come only from webhooks, so a poll
// fetches the levels alone.
func TestListeningPollSkipsIssues(t *testing.T) {
	f, c := newFake(t)
	src := testSource(c)
	src.Listen, src.Secret = "127.0.0.1:0", testSecret
	var polls atomic.Int32
	src.sleep = fastSleep(func(time.Duration) { polls.Add(1) })
	collect(t, src, func([]map[string]float64) bool { return polls.Load() >= 3 })
	sent := f.sent()
	if slices.ContainsFunc(sent, func(q string) bool { return kindOf(q) == "issues" }) {
		t.Errorf("a listening source searched for updated issues: %q", sent)
	}
	if !slices.ContainsFunc(sent, func(q string) bool { return kindOf(q) == "sla" }) {
		t.Errorf("no SLA search: %q", sent)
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
			body := issueUpdated("100", statusItem)
			req, _ := http.NewRequest(http.MethodPost, "http://"+a.String()+"/", strings.NewReader(body))
			req.Header.Set("X-Hub-Signature", sign(testSecret, body))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errc <- err
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errc <- fmt.Errorf("status %d", resp.StatusCode)
				return
			}
			errc <- nil
		case <-time.After(5 * time.Second):
			errc <- fmt.Errorf("never listened")
		}
	}()

	var moved float64
	collect(t, src, func(ts []map[string]float64) bool {
		moved += ts[len(ts)-1]["issues_transitioned"]
		return moved > 0
	})
	if err := <-errc; err != nil {
		t.Fatalf("delivering: %v", err)
	}

	// The server is shut down once Run returns.
	if conn, err := net.DialTimeout("tcp", bound, time.Second); err == nil {
		conn.Close()
		t.Errorf("%s still accepts connections after Run returned", bound)
	}
}
