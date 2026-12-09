package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "fake-token")
	c.now = func() time.Time { return t0 }
	return c
}

const runsBody = `{"total_count":2,"workflow_runs":[
 {"id":12,"workflow_id":7,"name":"CI","head_branch":"main","status":"completed","conclusion":"failure","run_attempt":2,"created_at":"2026-12-01T11:50:00Z"},
 {"id":11,"workflow_id":7,"name":"CI","head_branch":"main","status":"in_progress","conclusion":null,"run_attempt":1,"created_at":"2026-12-01T11:40:00Z"}]}`

func TestClientSendsGitHubHeaders(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer fake-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("Accept = %q", got)
		}
		if got := r.Header.Get("X-GitHub-Api-Version"); got != "2022-11-28" {
			t.Errorf("X-GitHub-Api-Version = %q", got)
		}
		if r.URL.Path != "/repos/acme/api/actions/runs" || r.URL.Query().Get("per_page") != "50" {
			t.Errorf("request = %s", r.URL)
		}
		fmt.Fprint(w, runsBody)
	})
	runs, err := c.runs(context.Background(), Repo{Owner: "acme", Name: "api"}, url.Values{"per_page": {"50"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %+v", runs)
	}
	want := run{ID: 12, WorkflowID: 7, Name: "CI", HeadBranch: "main", Status: "completed", Conclusion: "failure", RunAttempt: 2,
		CreatedAt: time.Date(2026, 12, 1, 11, 50, 0, 0, time.UTC)}
	if runs[0] != want {
		t.Errorf("runs[0] = %+v, want %+v", runs[0], want)
	}
}

// A repeat GET of a URL is conditional, and a 304 gives back what the
// last 200 did. Each URL keeps its own ETag.
func TestClientConditionalRequests(t *testing.T) {
	calls := map[string]int{}
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		branch := r.URL.Query().Get("branch")
		calls[branch]++
		etag := `W/"etag-` + branch + `"`
		inm := r.Header.Get("If-None-Match")
		switch calls[branch] {
		case 1:
			if inm != "" {
				t.Errorf("first GET for %q sent If-None-Match %q", branch, inm)
			}
		default:
			if inm != etag {
				t.Errorf("GET %d for %q sent If-None-Match %q, want %q", calls[branch], branch, inm, etag)
			}
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		fmt.Fprint(w, runsBody)
	})
	ctx := context.Background()
	repo := Repo{Owner: "acme", Name: "api"}
	for range 2 {
		for _, branch := range []string{"main", "dev"} {
			runs, err := c.runs(ctx, repo, url.Values{"branch": {branch}})
			if err != nil {
				t.Fatal(err)
			}
			if len(runs) != 2 || runs[0].ID != 12 {
				t.Errorf("branch %s: runs = %+v", branch, runs)
			}
		}
	}
	if calls["main"] != 2 || calls["dev"] != 2 {
		t.Errorf("calls = %v", calls)
	}
}

func TestClientDefaultBranch(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/api" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"full_name":"acme/api","default_branch":"trunk"}`)
	})
	b, err := c.defaultBranch(context.Background(), Repo{Owner: "acme", Name: "api"})
	if err != nil || b != "trunk" {
		t.Errorf("defaultBranch = %q, %v", b, err)
	}
}

func apiError(t *testing.T, err error) *APIError {
	t.Helper()
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error %v isn't an APIError", err)
	}
	return apiErr
}

// Rate limits: retry-after is how long to wait; with none, remaining 0
// waits until the reset; a 403 or 429 with neither waits a minute. A
// bare 403 is a rate limit only when its message says it's a secondary
// one.
func TestClientRateLimits(t *testing.T) {
	reset := strconv.FormatInt(t0.Add(90*time.Second).Unix(), 10)
	for _, tc := range []struct {
		name    string
		status  int
		headers map[string]string
		wait    time.Duration
		limited bool
		message string
	}{
		{"429 retry-after", 429, map[string]string{"Retry-After": "7"}, 7 * time.Second, true, ""},
		{"403 retry-after", 403, map[string]string{"Retry-After": "30"}, 30 * time.Second, true, ""},
		{"403 primary", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": reset}, 90 * time.Second, true, ""},
		{"429 bare", 429, nil, time.Minute, true, ""},
		{"403 bare", 403, map[string]string{"X-RateLimit-Remaining": "4000"}, time.Minute, false, ""},
		{"403 secondary", 403, nil, time.Minute, true, "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."},
		{"500", 500, nil, 0, false, ""},
	} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			for k, v := range tc.headers {
				w.Header().Set(k, v)
			}
			w.WriteHeader(tc.status)
			msg := tc.message
			if msg == "" {
				msg = "secret-ish body"
			}
			fmt.Fprintf(w, `{"message":%q}`, msg)
		})
		_, err := c.runs(context.Background(), Repo{Owner: "acme", Name: "api"}, nil)
		apiErr := apiError(t, err)
		if apiErr.Status != tc.status || apiErr.RetryAfter != tc.wait || apiErr.RateLimited != tc.limited {
			t.Errorf("%s: %+v, want wait %v, limited %v", tc.name, apiErr, tc.wait, tc.limited)
		}
		if strings.Contains(err.Error(), "secret-ish") {
			t.Errorf("%s: error %q holds the body", tc.name, err)
		}
	}
}

// A good answer with no requests left holds off until the reset.
func TestClientPausesWhenLimitSpent(t *testing.T) {
	reset := t0.Add(2 * time.Minute)
	remaining := "1"
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", remaining)
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		fmt.Fprint(w, runsBody)
	})
	repo := Repo{Owner: "acme", Name: "api"}
	if _, err := c.runs(context.Background(), repo, nil); err != nil {
		t.Fatal(err)
	}
	if got := c.pause(); got != 0 {
		t.Errorf("pause with requests left = %v", got)
	}
	remaining = "0"
	if _, err := c.runs(context.Background(), repo, nil); err != nil {
		t.Fatal(err)
	}
	if got := c.pause(); got != 2*time.Minute {
		t.Errorf("pause with none left = %v, want 2m", got)
	}
}

// The token goes only to the host it was given for.
func TestClientRefusesRedirectToAnotherHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token followed a redirect to another host")
		}
		fmt.Fprint(w, runsBody)
	}))
	t.Cleanup(other.Close)
	otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherURL+r.URL.Path, http.StatusFound)
	})
	if _, err := c.runs(context.Background(), Repo{Owner: "acme", Name: "api"}, nil); err == nil {
		t.Error("followed a redirect to another host")
	}

	// The same host is fine: GitHub redirects a renamed repo.
	c = testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/old/actions/runs" {
			http.Redirect(w, r, "/repos/acme/api/actions/runs", http.StatusMovedPermanently)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fake-token" {
			t.Error("no token after a same-host redirect")
		}
		fmt.Fprint(w, runsBody)
	})
	if _, err := c.runs(context.Background(), Repo{Owner: "acme", Name: "old"}, nil); err != nil {
		t.Errorf("same-host redirect: %v", err)
	}
}
