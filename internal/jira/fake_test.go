package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeAPI serves the searches and counts a poll makes, telling them
// apart by their JQL.
type fakeAPI struct {
	mu       sync.Mutex
	waiting  int
	breached []string // keys
	// issues are the raw issues an updated >= search finds, and
	// changelogs and comments the pages /issue/{id}/changelog and
	// /issue/{id}/comment give, by issue id.
	issues     []string
	changelogs map[string][]string
	comments   map[string][]string
	gets       []string
	// fail answers a kind of query ("waiting", "sla", "issues" or
	// "scope", a count of the whole scope) with
	// this status instead.
	fail       map[string]int
	retryAfter string
	jqls       []string
}

func (f *fakeAPI) set(fn func(f *fakeAPI)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// sent returns the JQL of every query so far.
func (f *fakeAPI) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.jqls...)
}

func kindOf(jql string) string {
	switch {
	case strings.Contains(jql, "breached()"):
		return "sla"
	case strings.Contains(jql, "updated >="):
		return "issues"
	case strings.Contains(jql, "status ="):
		return "waiting"
	}
	return "scope"
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == http.MethodGet {
		f.gets = append(f.gets, r.URL.Path)
		f.serveIssue(w, r)
		return
	}
	var body struct {
		JQL string `json:"jql"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.jqls = append(f.jqls, body.JQL)
	kind := kindOf(body.JQL)
	if code := f.fail[kind]; code != 0 {
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		w.WriteHeader(code)
		return
	}
	switch {
	case r.URL.Path == countPath && kind == "waiting":
		json.NewEncoder(w).Encode(map[string]int{"count": f.waiting})
	case r.URL.Path == countPath && kind == "scope":
		json.NewEncoder(w).Encode(map[string]int{"count": 1})
	case r.URL.Path == searchPath && kind == "sla":
		issues := []map[string]string{}
		for _, k := range f.breached {
			issues = append(issues, map[string]string{"id": "id-" + k, "key": k})
		}
		json.NewEncoder(w).Encode(map[string]any{"issues": issues})
	case r.URL.Path == searchPath && kind == "issues":
		fmt.Fprintf(w, `{"issues":[%s]}`, strings.Join(f.issues, ","))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// serveIssue answers /rest/api/3/issue/{id}/changelog and /comment, a
// page of at most two at a time from startAt.
func (f *fakeAPI) serveIssue(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/rest/api/3/issue/")
	id, what, _ := strings.Cut(rest, "/")
	all, key := f.changelogs[id], "values"
	if what == "comment" {
		all, key = f.comments[id], "comments"
	}
	if !ok || (what != "changelog" && what != "comment") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
	start = min(start, len(all))
	end := min(start+2, len(all))
	fmt.Fprintf(w, `{"startAt":%d,"total":%d,"isLast":%v,%q:[%s]}`, start, len(all), end == len(all), key, strings.Join(all[start:end], ","))
}

func newFake(t *testing.T) (*fakeAPI, *Client) {
	t.Helper()
	f := &fakeAPI{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, testClient(srv)
}
