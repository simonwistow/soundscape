package sentry

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

const (
	maxWebhookBody = 1 << 20 // 1 MiB
	dedupeSize     = 1024
	alertTTL       = 6 * time.Hour
)

// errorLevels are the levels that get their own error_events_<level> rate.
var errorLevels = map[string]bool{"fatal": true, "error": true, "warning": true, "info": true, "debug": true}

// webhooks receives Sentry's signed webhooks. It counts issue, error and
// event_alert deliveries until the next flush, and holds which metric
// alerts are open.
type webhooks struct {
	secret []byte
	now    func() time.Time

	mu       sync.Mutex
	counts   map[string]float64
	seen     map[string]struct{}
	ring     [dedupeSize]string
	next     int
	critical map[string]time.Time // metric alert id -> last seen
	warning  map[string]time.Time
	// pending holds each counted event, as it arrived, until the next
	// tick.
	pending source.Pending
}

// Events names the rates whose events are also reported one by one, as
// they arrive (see source.EventSource): every rate webhooks count.
var Events = []string{
	"issues_new", "issues_regressed", "issues_escalating", "issues_resolved",
	"error_events", "error_events_fatal", "error_events_error", "error_events_warning",
	"error_events_info", "error_events_debug", "error_events_unhandled", "event_alerts",
	"upstream_failures", "upstream_attempts", "timeouts",
	"uptime_failures", "uptime_recoveries", "cron_failures",
}

// count counts n of an event that has just arrived, and notes each to
// be played WebhookDelay later. The caller holds mu.
func (h *webhooks) count(name string, n float64) {
	h.counts[name] += n
	at := h.now()
	for range int(n) {
		h.pending.Add(name, at, source.WebhookDelay)
	}
}

// takeEvents returns the events since the last call.
func (h *webhooks) takeEvents() []source.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pending.Take()
}

func newWebhooks(secret string, now func() time.Time) *webhooks {
	return &webhooks{
		secret:   []byte(secret),
		now:      now,
		counts:   make(map[string]float64),
		seen:     make(map[string]struct{}, dedupeSize),
		critical: make(map[string]time.Time),
		warning:  make(map[string]time.Time),
	}
}

// payload holds the few fields of a webhook body that the source uses.
type payload struct {
	Action string `json:"action"`
	Data   struct {
		Issue struct {
			Substatus     string `json:"substatus"`
			IssueCategory string `json:"issueCategory"`
			IssueType     string `json:"issueType"`
			Project       struct {
				ID   flexID `json:"id"`
				Slug string `json:"slug"`
			} `json:"project"`
		} `json:"issue"`
		Error struct {
			Title     string    `json:"title"`
			Level     string    `json:"level"`
			Project   flexID    `json:"project"`
			Exception exception `json:"exception"`
		} `json:"error"`
		Event struct {
			Level string `json:"level"`
		} `json:"event"`
		MetricAlert struct {
			ID flexID `json:"id"`
		} `json:"metric_alert"`
	} `json:"data"`
}

// exception holds only whether each exception was handled. Its tags and
// the rest are left undecoded, as Sentry sends them in more than one shape.
type exception struct {
	Values []struct {
		Mechanism *struct {
			Handled *bool `json:"handled"`
		} `json:"mechanism"`
	} `json:"values"`
}

// unhandled reports whether any exception has a mechanism that says it
// wasn't handled. A message event, or one with no mechanism, counts as
// handled.
func (e exception) unhandled() bool {
	for _, v := range e.Values {
		if m := v.Mechanism; m != nil && m.Handled != nil && !*m.Handled {
			return true
		}
	}
	return false
}

// flexID is an id that Sentry sends as a string in some payloads and a
// number in others.
type flexID string

func (f *flexID) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = flexID(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexID(n.String())
	return nil
}

// ServeHTTP answers only POST /webhook. Error responses carry nothing
// beyond the status, and nothing waits on the tick.
func (h *webhooks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/webhook" {
		http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			log.Printf("sentry: webhook from %s is over %d bytes; ignoring it", r.RemoteAddr, maxWebhookBody)
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		log.Printf("sentry: reading webhook from %s: %v", r.RemoteAddr, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	if !h.signed(r.Header.Get("Sentry-Hook-Signature"), body) {
		log.Printf("sentry: webhook from %s has a missing or wrong signature; ignoring it", r.RemoteAddr)
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	var p payload
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&p); err != nil {
		log.Printf("sentry: webhook from %s isn't JSON Sentry sends: %v", r.RemoteAddr, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	h.mu.Lock()
	if h.duplicate(r.Header.Get("Request-ID")) {
		h.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		return
	}
	h.apply(r.Header.Get("Sentry-Hook-Resource"), &p)
	h.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

// signed reports whether sig is the hex HMAC-SHA256 of body under the
// client secret.
func (h *webhooks) signed(sig string, body []byte) bool {
	got, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(sig)))
	if err != nil || len(got) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// duplicate reports whether id was among the last dedupeSize ids seen,
// and remembers it if not. A delivery with no id is never a duplicate.
// The caller holds mu.
func (h *webhooks) duplicate(id string) bool {
	if id == "" {
		return false
	}
	if _, ok := h.seen[id]; ok {
		return true
	}
	if old := h.ring[h.next]; old != "" {
		delete(h.seen, old)
	}
	h.ring[h.next] = id
	h.next = (h.next + 1) % dedupeSize
	h.seen[id] = struct{}{}
	return false
}

// apply counts one delivery, or updates the open metric alerts. The
// caller holds mu.
func (h *webhooks) apply(resource string, p *payload) {
	switch resource {
	case "issue":
		if p.Data.Issue.IssueCategory == "outage" {
			h.outage(p)
			return
		}
		switch {
		case p.Action == "created":
			h.count("issues_new", 1)
		case p.Action == "unresolved" && p.Data.Issue.Substatus == "regressed":
			h.count("issues_regressed", 1)
		case p.Action == "unresolved" && p.Data.Issue.Substatus == "escalating":
			h.count("issues_escalating", 1)
		case p.Action == "resolved":
			h.count("issues_resolved", 1)
		}
	case "error":
		if p.Action == "created" {
			h.count("error_events", 1)
			if lvl := p.Data.Error.Level; errorLevels[lvl] {
				h.count("error_events_"+lvl, 1)
			}
			if p.Data.Error.Exception.unhandled() {
				h.count("error_events_unhandled", 1)
			}
			for k, v := range classify(p.Data.Error.Title) {
				h.count(k, v)
			}
		}
	case "event_alert":
		if p.Action == "triggered" {
			h.count("event_alerts", 1)
		}
	case "metric_alert":
		id := string(p.Data.MetricAlert.ID)
		if id == "" {
			return
		}
		now := h.now()
		switch p.Action {
		case "critical":
			h.critical[id] = now
			delete(h.warning, id)
		case "warning":
			h.warning[id] = now
			delete(h.critical, id)
		case "resolved":
			delete(h.critical, id)
			delete(h.warning, id)
		}
	}
}

// outage counts an issue in the outage category, which uptime and cron
// monitors raise, apart from other issues. An outage that starts or comes
// back counts as a failure; only an uptime monitor's counts as a recovery
// when it resolves. The caller holds mu.
func (h *webhooks) outage(p *payload) {
	failed := p.Action == "created" || (p.Action == "unresolved" && p.Data.Issue.Substatus == "regressed")
	switch p.Data.Issue.IssueType {
	case "uptime_domain_failure":
		if failed {
			h.count("uptime_failures", 1)
		} else if p.Action == "resolved" {
			h.count("uptime_recoveries", 1)
		}
	case "monitor_check_in_failure":
		if failed {
			h.count("cron_failures", 1)
		}
	}
}

// flush returns the counts since the last flush as per-second rates over
// elapsed seconds, and resets them, as wikipedia's counter does.
func (h *webhooks) flush(elapsed float64) map[string]float64 {
	if elapsed <= 0 {
		elapsed = 1
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]float64, len(h.counts))
	for k, v := range h.counts {
		if v != 0 {
			out[k] = v / elapsed
		}
	}
	h.counts = make(map[string]float64)
	return out
}

// levels drops metric alerts not seen for alertTTL, and returns how many
// are open at each severity.
func (h *webhooks) levels() map[string]float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for _, set := range []map[string]time.Time{h.critical, h.warning} {
		for id, seen := range set {
			if now.Sub(seen) > alertTTL {
				delete(set, id)
			}
		}
	}
	return map[string]float64{
		"alerts_critical": float64(len(h.critical)),
		"alerts_warning":  float64(len(h.warning)),
	}
}
