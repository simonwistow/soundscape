package jira

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	maxWebhookBody = 1 << 20 // 1 MiB
	shutdownWait   = 2 * time.Second
)

// webhooks receives Jira's webhooks. An admin webhook with a secret is
// signed: X-Hub-Signature holds sha256= and the HMAC-SHA256 of the body.
// A Jira Automation rule's web request isn't signed, so it must carry
// the secret itself, in the X-Soundscape-Secret header or as the Basic
// auth password, and its body says what happened:
//
//	{"event": "created", "issue": "{{issue.key}}", "id": "optional"}
//
// event is created, transitioned, commented, resolved or reopened, and
// an id, if given, is remembered so a repeat counts once.
//
// Jira counts only 200 as delivered and retries anything else, so a
// valid delivery is always answered 200, even when it's ignored. A
// retry carries the same X-Atlassian-Webhook-Identifier, which is
// remembered so it counts once.
type webhooks struct {
	secret  []byte
	st      *state
	now     func() time.Time
	verbose bool
}

func newWebhooks(secret string, st *state, now func() time.Time, verbose bool) *webhooks {
	if now == nil {
		now = time.Now
	}
	return &webhooks{secret: []byte(secret), st: st, now: now, verbose: verbose}
}

// hookPayload is the part of a Jira webhook the source uses.
type hookPayload struct {
	WebhookEvent string   `json:"webhookEvent"`
	Issue        issueRef `json:"issue"`
	Changelog    *history `json:"changelog"`
	Comment      *comment `json:"comment"`

	// An Automation rule's body.
	Event string `json:"event"`
	ID    string `json:"id"`
}

// issueRef is a webhook's issue: an object with its id from Jira, or a
// string, the key, from an Automation rule.
type issueRef struct {
	ID, Key string
}

func (i *issueRef) UnmarshalJSON(b []byte) error {
	if json.Unmarshal(b, &i.Key) == nil {
		return nil
	}
	var o struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	err := json.Unmarshal(b, &o)
	i.ID, i.Key = o.ID, o.Key
	return err
}

// automationEvents are the rates an Automation rule's events count.
var automationEvents = map[string]string{
	"created":      "issues_created",
	"transitioned": "issues_transitioned",
	"commented":    "issues_commented",
	"resolved":     "issues_resolved",
	"reopened":     "issues_reopened",
}

func (h *webhooks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	signature := r.Header.Get("X-Hub-Signature")
	if signature == "" && !h.hasSecret(r) {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		// A broken connection: there's no one to answer.
		return
	}
	if signature != "" && !h.signed(body, signature) {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if !h.st.received(r.Header.Get("X-Atlassian-Webhook-Identifier"), h.now()) {
		w.WriteHeader(http.StatusOK) // a retry of one already taken
		return
	}

	var p hookPayload
	if json.Unmarshal(body, &p) != nil {
		if h.verbose {
			log.Printf("jira: ignoring a webhook that isn't a JSON object")
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if p.WebhookEvent == "" && p.Event != "" {
		h.automationEvent(p)
	} else {
		h.jiraEvent(p)
	}
	w.WriteHeader(http.StatusOK)
}

// automationEvent counts an Automation rule's event. Without an id
// there's nothing to dedupe on, so every request counts.
func (h *webhooks) automationEvent(p hookPayload) {
	rate, ok := automationEvents[p.Event]
	if !ok {
		if h.verbose {
			log.Printf("jira: ignoring Automation event %q", truncate(p.Event, 40))
		}
		return
	}
	key := ""
	if p.ID != "" {
		key = "automation/" + p.Event + "/" + p.ID
	}
	h.st.event(key, h.now(), rate)
	if h.verbose {
		log.Printf("jira: Automation %s", p.Event)
	}
}

// hasSecret reports whether r carries the secret, in the header or as
// the Basic auth password (any username).
func (h *webhooks) hasSecret(r *http.Request) bool {
	ok := false
	if v := r.Header.Get("X-Soundscape-Secret"); v != "" {
		ok = subtle.ConstantTimeCompare([]byte(v), h.secret) == 1
	}
	if _, pw, has := r.BasicAuth(); has && pw != "" {
		ok = ok || subtle.ConstantTimeCompare([]byte(pw), h.secret) == 1
	}
	return ok
}

// jiraEvent counts an admin webhook's event. A comment counts only from
// comment_created: the jira:issue_updated Jira also sends for it has no
// changelog, so counts nothing.
func (h *webhooks) jiraEvent(p hookPayload) {
	now := h.now()
	switch {
	case p.WebhookEvent == "jira:issue_created" && p.Issue.ID != "":
		h.st.event("issue/"+p.Issue.ID+"/created", now, "issues_created")
	case p.WebhookEvent == "jira:issue_updated" && p.Changelog != nil && p.Changelog.ID != "":
		h.st.event("history/"+p.Changelog.ID, now, changes(*p.Changelog)...)
	case p.WebhookEvent == "comment_created" && p.Comment != nil && p.Comment.ID != "":
		h.st.event("comment/"+p.Comment.ID, now, "issues_commented")
	default:
		if h.verbose {
			log.Printf("jira: ignoring webhook event %q", truncate(p.WebhookEvent, 40))
		}
		return
	}
	if h.verbose {
		log.Printf("jira: webhook %s, issue %s", truncate(p.WebhookEvent, 40), truncate(p.Issue.ID, 20))
	}
}

// signed reports whether signature, as X-Hub-Signature gives it, is the
// HMAC-SHA256 of body with the secret.
func (h *webhooks) signed(body []byte, signature string) bool {
	hexSum, ok := strings.CutPrefix(signature, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSum)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(body)
	return subtle.ConstantTimeCompare(got, mac.Sum(nil)) == 1
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// serve runs the webhook server on l until ctx is done, then shuts it
// down, waiting up to shutdownWait for deliveries in flight. It returns
// once the server has stopped.
func serve(ctx context.Context, l net.Listener, h http.Handler) {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("jira: webhook server stopped: %v", err)
		}
	}()
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	if srv.Shutdown(sctx) != nil {
		srv.Close()
	}
	<-done
}
