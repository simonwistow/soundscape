package sentry

import (
	"net/http"
	"testing"
)

// pick returns only the named keys of m that are set.
func pick(m map[string]float64, keys ...string) map[string]float64 {
	out := map[string]float64{}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

// The titles are real ones from an organisation's web-service client,
// which retries a call before it reports it.
func TestClassifyUpstream(t *testing.T) {
	for _, tc := range []struct {
		title              string
		failures, attempts float64
	}{
		{title: "WebService EmailLogin failed after 3 attempts", failures: 1, attempts: 3},
		{title: "WebService EmailLogin failed after 1 attempt (cURL 28: Operation timed out after 120002 milliseconds with 0 bytes received)", failures: 1, attempts: 1},
		{title: "WebService EmailLogin failed after 3 attempts (cURL 1: Unsupported HTTP/1 subversion in response)", failures: 1, attempts: 3},
		{title: "WEBSERVICE FAILED AFTER 2 ATTEMPTS", failures: 1, attempts: 2},
		{title: "WebService Search failed after 500 attempts", failures: 1, attempts: 20},
		{title: "WebService Search failed after 0 attempts", failures: 1, attempts: 1},
		{title: "The HubSpot connection test failed"},
		{title: "Integration connection test failed: 5 out of 6 tests passed"},
		{title: ""},
	} {
		got := pick(classify(tc.title), "upstream_failures", "upstream_attempts")
		want := map[string]float64{}
		if tc.failures > 0 {
			want = map[string]float64{"upstream_failures": tc.failures, "upstream_attempts": tc.attempts}
		}
		if !equal(got, want) {
			t.Errorf("classify(%q) = %v, want %v", tc.title, got, want)
		}
	}
}

func TestUpstreamErrorWebhook(t *testing.T) {
	h, _ := newTestHooks()
	body := `{"action":"created","data":{"error":{"title":"WebService EmailLogin failed after 3 attempts","level":"error","project":7}}}`
	for range 2 {
		if got := deliver(t, h, "error", "", body); got != http.StatusOK {
			t.Fatalf("error webhook = %d, want 200", got)
		}
	}
	got := pick(h.flush(2), "upstream_failures", "upstream_attempts")
	if want := map[string]float64{"upstream_failures": 1, "upstream_attempts": 3}; !equal(got, want) {
		t.Errorf("flush(2) after two deliveries of 3 attempts = %v, want %v", got, want)
	}
}

func TestClassifyTimeouts(t *testing.T) {
	for _, tc := range []struct {
		title string
		want  bool
	}{
		{title: "cURL 28: Operation timed out after 30002 milliseconds", want: true},
		{title: "GatewayTimeout: upstream", want: true},
		{title: "ConnectTimeoutError", want: true},
		{title: "Request Timeout", want: true},
		{title: "Undefined variable $SagePayID"},
		{title: "cURL 56: Recv failure: Connection reset by peer"},
		{title: "timestamp out of range"},
	} {
		got := classify(tc.title)["timeouts"]
		if want := map[bool]float64{true: 1}[tc.want]; got != want {
			t.Errorf("classify(%q) timeouts = %v, want %v", tc.title, got, want)
		}
	}

	// An upstream failure that timed out counts in both classes.
	title := "WebService EmailLogin failed after 1 attempt (cURL 28: Operation timed out after 120002 milliseconds with 0 bytes received)"
	got := pick(classify(title), "upstream_failures", "upstream_attempts", "timeouts")
	if want := map[string]float64{"upstream_failures": 1, "upstream_attempts": 1, "timeouts": 1}; !equal(got, want) {
		t.Errorf("classify(%q) = %v, want %v", title, got, want)
	}
}

// Laravel reports a failed scheduled command with a title like these.
func TestClassifyScheduledCommand(t *testing.T) {
	for _, tc := range []struct {
		title string
		want  bool
	}{
		{title: "Exception: Scheduled command ['/usr/bin/php8.4' 'artisan' hubspot:check-connection] failed with exit code [1].", want: true},
		{title: "scheduled command x failed with exit code 2", want: true},
		{title: "The HubSpot connection test failed"},
		{title: "Command failed with exit code 1"},
	} {
		got := classify(tc.title)["cron_failures"]
		if want := map[bool]float64{true: 1}[tc.want]; got != want {
			t.Errorf("classify(%q) cron_failures = %v, want %v", tc.title, got, want)
		}
	}
}
