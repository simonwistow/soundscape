package betterstack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testClient(srv *httptest.Server, team string) *Client {
	c := NewClient(srv.URL, "tok", team)
	c.HTTP = srv.Client()
	return c
}

func collectIDs(t *testing.T, c *Client, path string) ([]string, error) {
	t.Helper()
	var ids []string
	err := c.list(context.Background(), path, url.Values{"per_page": {"2"}}, func(raw json.RawMessage) error {
		var item struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		ids = append(ids, item.ID)
		return nil
	})
	return ids, err
}

func TestClientSendsBearerAndTeam(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		fmt.Fprint(w, `{"data":[],"pagination":{"next":null}}`)
	}))
	defer srv.Close()

	if _, err := collectIDs(t, testClient(srv, "t42"), "/api/v4/monitors"); err != nil {
		t.Fatal(err)
	}
	if h := got.Header.Get("Authorization"); h != "Bearer tok" {
		t.Errorf("Authorization = %q", h)
	}
	if h := got.Header.Get("Accept"); h != "application/json" {
		t.Errorf("Accept = %q", h)
	}
	if q := got.URL.Query(); q.Get("team_id") != "t42" || q.Get("per_page") != "2" || got.URL.Path != "/api/v4/monitors" {
		t.Errorf("request = %s", got.URL)
	}

	if _, err := collectIDs(t, testClient(srv, ""), "/api/v4/monitors"); err != nil {
		t.Fatal(err)
	}
	if got.URL.Query().Has("team_id") {
		t.Errorf("team_id sent without a team: %s", got.URL)
	}
}

func TestClientFollowsPagination(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("team_id") != "t1" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Query().Get("page") {
		case "", "1":
			fmt.Fprintf(w, `{"data":[{"id":"1","attributes":{}},{"id":"2","attributes":{}}],"pagination":{"next":%q}}`, srv.URL+r.URL.Path+"?page=2&per_page=2")
		case "2":
			fmt.Fprintf(w, `{"data":[{"id":"3","attributes":{}}],"pagination":{"next":%q}}`, srv.URL+r.URL.Path+"?page=3&per_page=2")
		default:
			fmt.Fprint(w, `{"data":[{"id":"4","attributes":{}}],"pagination":{"next":null}}`)
		}
	}))
	defer srv.Close()

	ids, err := collectIDs(t, testClient(srv, "t1"), "/api/v4/heartbeats")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "1,2,3,4" {
		t.Errorf("ids = %v", ids)
	}
}

func TestClientStopsAfterTooManyPages(t *testing.T) {
	var srv *httptest.Server
	pages := 0
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		fmt.Fprintf(w, `{"data":[],"pagination":{"next":%q}}`, srv.URL+"/api/v4/monitors?page=x")
	}))
	defer srv.Close()
	if _, err := collectIDs(t, testClient(srv, ""), "/api/v4/monitors"); err == nil {
		t.Error("an endless list ended without an error")
	}
	if pages > maxPages {
		t.Errorf("fetched %d pages", pages)
	}
}

func TestClientRefusesForeignNextHost(t *testing.T) {
	foreignHit := false
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHit = true
		fmt.Fprint(w, `{"data":[],"pagination":{"next":null}}`)
	}))
	defer foreign.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"data":[{"id":"1"}],"pagination":{"next":%q}}`, foreign.URL+"/api/v4/monitors?page=2")
	}))
	defer srv.Close()

	_, err := collectIDs(t, testClient(srv, ""), "/api/v4/monitors")
	if err == nil {
		t.Error("followed a next link to another host")
	}
	if foreignHit {
		t.Error("the token went to another host")
	}
}

func TestClientParsesRetryAfter(t *testing.T) {
	retryAfter := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", retryAfter)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	for _, tc := range []struct {
		header   string
		min, max time.Duration
	}{
		{"120", 120 * time.Second, 120 * time.Second},
		{time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), 58 * time.Minute, 61 * time.Minute},
		{time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat), 0, 0},
		{"soon", 0, 0},
	} {
		retryAfter = tc.header
		_, err := collectIDs(t, testClient(srv, ""), "/api/v4/monitors")
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("Retry-After %q: error %v isn't an *APIError", tc.header, err)
		}
		if apiErr.Status != http.StatusTooManyRequests {
			t.Errorf("status = %d", apiErr.Status)
		}
		if apiErr.RetryAfter < tc.min || apiErr.RetryAfter > tc.max {
			t.Errorf("Retry-After %q gave %v, want %v..%v", tc.header, apiErr.RetryAfter, tc.min, tc.max)
		}
	}
}

func TestClientErrorOmitsBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"errors":"leaky-body-detail"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()

	_, err := collectIDs(t, testClient(srv, ""), "/api/v4/monitors")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 500 {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "leaky") || strings.Contains(err.Error(), "tok") {
		t.Errorf("error text %q holds the body or token", err)
	}
}
