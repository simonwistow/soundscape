package sentry

import (
	"net/http"
	"slices"
	"testing"

	"github.com/simonwistow/soundscape/internal/source"
)

func metricsOf(evs []source.Event) []string {
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Metric
	}
	slices.Sort(out)
	return out
}

func TestWebhookEventsPlaySoonAfterTheyArrive(t *testing.T) {
	h, clock := newTestHooks()
	arrived := clock.t
	if got := deliver(t, h, "issue", "", `{"action":"created","data":{"issue":{"project":{"id":"1"}}}}`); got != http.StatusOK {
		t.Fatalf("issue = %d", got)
	}
	evs := h.takeEvents()
	if len(evs) != 1 || evs[0].Metric != "issues_new" || !evs[0].At.Equal(arrived) || evs[0].Delay != source.WebhookDelay {
		t.Errorf("events = %v, want issues_new at %v, %v later", evs, arrived, source.WebhookDelay)
	}
	if again := h.takeEvents(); len(again) != 0 {
		t.Errorf("events taken twice: %v", again)
	}
}

func TestEachRetryAttemptIsAnEvent(t *testing.T) {
	h, _ := newTestHooks()
	body := `{"action":"created","data":{"error":{"level":"error","title":"WebService Login failed after 3 attempts","project":7}}}`
	if got := deliver(t, h, "error", "", body); got != http.StatusOK {
		t.Fatalf("error = %d", got)
	}
	want := []string{"error_events", "error_events_error", "upstream_attempts", "upstream_attempts", "upstream_attempts", "upstream_failures"}
	if got := metricsOf(h.takeEvents()); !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestADuplicateDeliveryIsNoEvent(t *testing.T) {
	h, _ := newTestHooks()
	body := `{"action":"resolved","data":{"issue":{"project":{"id":"1"}}}}`
	deliver(t, h, "issue", "req-1", body)
	deliver(t, h, "issue", "req-1", body)
	if got := h.takeEvents(); len(got) != 1 {
		t.Errorf("events = %v, want one", got)
	}
}

func TestEventsAreTheWebhookRates(t *testing.T) {
	for _, m := range Events {
		if !slices.Contains(Metrics, m) {
			t.Errorf("event %s isn't a metric", m)
		}
	}
	for _, polled := range []string{"transactions", "errors", "uptime_down", "alerts_critical"} {
		if slices.Contains(Events, polled) {
			t.Errorf("%s is a level or a polled rate, not an event", polled)
		}
	}
}
