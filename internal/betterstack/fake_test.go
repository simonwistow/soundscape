package betterstack

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// fakeAPI serves the four calls a poll makes.
type fakeAPI struct {
	mu         sync.Mutex
	monitors   []string // statuses
	heartbeats []string
	open       []fakeIncident
	resolved   []fakeIncident
	// fail answers a path with this status instead.
	fail       map[string]int
	retryAfter string
	calls      int
}

type fakeIncident struct {
	ID, Status, AcknowledgedAt, ResolvedAt string
}

func (f *fakeAPI) set(fn func(f *fakeAPI)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if code := f.fail[r.URL.Path]; code != 0 {
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		w.WriteHeader(code)
		return
	}
	var data []any
	statuses := func(ss []string) {
		for i, s := range ss {
			data = append(data, map[string]any{"id": string(rune('a' + i)), "type": "x", "attributes": map[string]any{"status": s}})
		}
	}
	incidents := func(is []fakeIncident) {
		for _, i := range is {
			attrs := map[string]any{"status": i.Status, "acknowledged_at": nil, "resolved_at": nil}
			if i.AcknowledgedAt != "" {
				attrs["acknowledged_at"] = i.AcknowledgedAt
			}
			if i.ResolvedAt != "" {
				attrs["resolved_at"] = i.ResolvedAt
			}
			data = append(data, map[string]any{"id": i.ID, "type": "incident", "attributes": attrs})
		}
	}
	switch r.URL.Path {
	case "/api/v4/monitors":
		statuses(f.monitors)
	case "/api/v4/heartbeats":
		statuses(f.heartbeats)
	case "/api/v8/incidents":
		if r.URL.Query().Get("resolved") == "true" {
			incidents(f.resolved)
		} else {
			incidents(f.open)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if data == nil {
		data = []any{}
	}
	json.NewEncoder(w).Encode(map[string]any{"data": data, "pagination": map[string]any{"next": nil}})
}

func newFake(t *testing.T) (*fakeAPI, *Client) {
	t.Helper()
	f := &fakeAPI{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "tok", "")
	c.HTTP = srv.Client()
	return f, c
}
