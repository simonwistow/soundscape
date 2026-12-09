package jira

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// automate posts body as a Jira Automation rule's web request does,
// with auth setting the secret.
func automate(h http.Handler, body string, auth func(*http.Request)) int {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if auth != nil {
		auth(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func secretHeader(secret string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("X-Soundscape-Secret", secret) }
}

func basicAuth(secret string) func(*http.Request) {
	return func(r *http.Request) { r.SetBasicAuth("jira", secret) }
}

func TestAutomationCountsEachEvent(t *testing.T) {
	for name, auth := range map[string]func(*http.Request){
		"header":     secretHeader(testSecret),
		"basic auth": basicAuth(testSecret),
	} {
		h, st := testHooks(testSecret)
		for _, event := range []string{"created", "transitioned", "commented", "resolved", "reopened"} {
			if code := automate(h, `{"event":"`+event+`","issue":"OPS-1"}`, auth); code != http.StatusOK {
				t.Errorf("%s: %s gave %d, want 200", name, event, code)
			}
		}
		m := st.snapshot(t0.Add(time.Minute), 1)
		for _, k := range []string{"issues_created", "issues_transitioned", "issues_commented", "issues_resolved", "issues_reopened"} {
			if m[k] != 1 {
				t.Errorf("%s: %s = %v, want 1", name, k, m[k])
			}
		}
		if m["webhooks_received"] != 5 {
			t.Errorf("%s: webhooks_received = %v, want 5", name, m["webhooks_received"])
		}
	}
}

func TestAutomationRejectsWrongSecret401(t *testing.T) {
	h, st := testHooks(testSecret)
	for name, auth := range map[string]func(*http.Request){
		"none":         nil,
		"wrong header": secretHeader("not the secret at all"),
		"wrong basic":  basicAuth("not the secret at all"),
		"prefix":       secretHeader(testSecret[:16]),
	} {
		if code := automate(h, `{"event":"created","issue":"OPS-1"}`, auth); code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, code)
		}
	}
	if m := st.snapshot(t0.Add(time.Minute), 1); m["issues_created"] != 0 || m["webhooks_received"] != 0 {
		t.Errorf("a refused request counted: %v", m)
	}
}

func TestAutomationIgnoresUnknownEvent(t *testing.T) {
	h, st := testHooks(testSecret)
	if code := automate(h, `{"event":"exploded","issue":"OPS-1"}`, secretHeader(testSecret)); code != http.StatusOK {
		t.Errorf("an unknown event gave %d, want 200", code)
	}
	m := st.snapshot(t0.Add(time.Minute), 1)
	for _, k := range rates {
		if k != "webhooks_received" && m[k] != 0 {
			t.Errorf("%s = %v", k, m[k])
		}
	}
}

// A rule can send an id, such as {{issue.key}}-{{now.millis}}, so a
// request sent twice counts once.
func TestAutomationRepeatedIDCountsOnce(t *testing.T) {
	h, st := testHooks(testSecret)
	for range 2 {
		automate(h, `{"event":"resolved","issue":"OPS-1","id":"OPS-1-1765274400000"}`, secretHeader(testSecret))
	}
	automate(h, `{"event":"resolved","issue":"OPS-1","id":"OPS-1-1765274499999"}`, secretHeader(testSecret))
	if m := st.snapshot(t0.Add(time.Minute), 1); m["issues_resolved"] != 2 {
		t.Errorf("issues_resolved = %v, want 2", m["issues_resolved"])
	}
}
