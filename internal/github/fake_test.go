package github

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI serves the calls the source makes: a repo, and its workflow
// runs, all of them or a branch's completed ones.
type fakeAPI struct {
	mu       sync.Mutex
	branches map[string]string // full name -> default branch
	runs     map[string][]fakeRun
	// fail answers a path with this status instead, and headers.
	fail    map[string]int
	headers map[string]string
	calls   []string
}

type fakeRun struct {
	ID, Workflow int64
	Branch       string
	Status       string // queued, in_progress or a conclusion
	Attempt      int
	Created      time.Time
	// Head is the repo the run's commit came from, such as a fork's for
	// a pull request; the repo itself when empty.
	Head string
}

func (f *fakeAPI) set(fn func(f *fakeAPI)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.URL.RequestURI())
	if code := f.fail[r.URL.Path]; code != 0 {
		for k, v := range f.headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(code)
		return
	}
	full, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/repos/"), "/actions/")
	switch {
	case rest == "" && !strings.Contains(r.URL.Path, "/actions"):
		b, ok := f.branches[full]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"full_name": full, "default_branch": b})
	case rest == "runs":
		q := r.URL.Query()
		var out []any
		for _, fr := range f.runs[full] {
			status, conclusion := fr.Status, any(nil)
			switch fr.Status {
			case "queued", "requested", "waiting", "pending", "in_progress":
			default:
				status, conclusion = "completed", fr.Status
			}
			if b := q.Get("branch"); b != "" && fr.Branch != b {
				continue
			}
			if s := q.Get("status"); s != "" && s != status {
				continue
			}
			attempt := fr.Attempt
			if attempt == 0 {
				attempt = 1
			}
			head := fr.Head
			if head == "" {
				head = full
			}
			out = append(out, map[string]any{
				"id": fr.ID, "workflow_id": fr.Workflow, "name": "CI", "head_branch": fr.Branch,
				"status": status, "conclusion": conclusion, "run_attempt": attempt,
				"created_at":      fr.Created.Format(time.RFC3339),
				"head_repository": map[string]string{"full_name": head},
			})
		}
		if out == nil {
			out = []any{}
		}
		json.NewEncoder(w).Encode(map[string]any{"total_count": len(out), "workflow_runs": out})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newFake(t *testing.T) (*fakeAPI, *Client) {
	t.Helper()
	f := &fakeAPI{branches: map[string]string{"acme/api": "main"}, runs: map[string][]fakeRun{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, NewClient(srv.URL, "fake-token")
}

// ago is a time before t0.
func ago(d time.Duration) time.Time { return t0.Add(-d) }
