package jira

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testClient(srv *httptest.Server) *Client {
	c := NewClient(srv.URL, testEmail, testToken)
	c.HTTP = srv.Client()
	return c
}

// searchBody is what the client posts to search/jql.
type searchBody struct {
	JQL           string   `json:"jql"`
	Fields        []string `json:"fields"`
	Expand        string   `json:"expand"`
	MaxResults    int      `json:"maxResults"`
	NextPageToken *string  `json:"nextPageToken"`
}

func keys(t *testing.T, c *Client, jql string) ([]string, error) {
	t.Helper()
	var out []string
	err := c.search(context.Background(), jql, []string{"key"}, "", func(i issue) error {
		out = append(out, i.Key)
		return nil
	})
	return out, err
}

func TestSearchSendsAuthAndBody(t *testing.T) {
	var got *http.Request
	var body searchBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &body); err != nil {
			t.Errorf("body %s: %v", b, err)
		}
		fmt.Fprint(w, `{"issues":[{"id":"10001","key":"OPS-1","fields":{}}]}`)
	}))
	defer srv.Close()

	c := testClient(srv)
	err := c.search(context.Background(), `project in ("OPS")`, []string{"created", "status"}, "changelog", func(issue) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost || got.URL.Path != "/rest/api/3/search/jql" {
		t.Errorf("request = %s %s", got.Method, got.URL.Path)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(testEmail+":"+testToken))
	if h := got.Header.Get("Authorization"); h != want {
		t.Errorf("Authorization = %q, want Basic email:token", h)
	}
	if got.Header.Get("Accept") != "application/json" || got.Header.Get("Content-Type") != "application/json" {
		t.Errorf("Accept %q, Content-Type %q", got.Header.Get("Accept"), got.Header.Get("Content-Type"))
	}
	if body.JQL != `project in ("OPS")` || strings.Join(body.Fields, ",") != "created,status" || body.Expand != "changelog" || body.MaxResults != pageSize {
		t.Errorf("body = %+v", body)
	}
	if body.NextPageToken != nil {
		t.Errorf("the first page sent nextPageToken %q", *body.NextPageToken)
	}
}

func TestSearchFollowsNextPageToken(t *testing.T) {
	var tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body searchBody
		json.NewDecoder(r.Body).Decode(&body)
		tok := ""
		if body.NextPageToken != nil {
			tok = *body.NextPageToken
		}
		tokens = append(tokens, tok)
		switch tok {
		case "":
			fmt.Fprint(w, `{"issues":[{"key":"OPS-1"},{"key":"OPS-2"}],"nextPageToken":"p2","isLast":true}`)
		case "p2":
			fmt.Fprint(w, `{"issues":[{"key":"OPS-3"}],"nextPageToken":"p3"}`)
		default:
			fmt.Fprint(w, `{"issues":[{"key":"OPS-4"}]}`)
		}
	}))
	defer srv.Close()

	got, err := keys(t, testClient(srv), "project = OPS")
	if err != nil {
		t.Fatal(err)
	}
	// isLast is unreliable, so it's ignored: only a missing token ends it.
	if strings.Join(got, ",") != "OPS-1,OPS-2,OPS-3,OPS-4" || strings.Join(tokens, ",") != ",p2,p3" {
		t.Errorf("keys %q after tokens %q", got, tokens)
	}
}

// Jira has been seen handing back the token it was given, which would
// loop for ever.
func TestSearchStopsOnRepeatedToken(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprintf(w, `{"issues":[{"key":"OPS-%d"}],"nextPageToken":"same"}`, calls)
	}))
	defer srv.Close()

	got, err := keys(t, testClient(srv), "project = OPS")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(got) != 2 {
		t.Errorf("%d calls gave %q, want 2", calls, got)
	}
}

func TestSearchStopsAtPageCap(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprintf(w, `{"issues":[],"nextPageToken":"t%d"}`, calls)
	}))
	defer srv.Close()

	_, err := keys(t, testClient(srv), "project = OPS")
	if err == nil || !strings.Contains(err.Error(), "pages") {
		t.Errorf("err = %v, want one about too many pages", err)
	}
	if calls != maxPages {
		t.Errorf("%d calls, want %d", calls, maxPages)
	}
}

func TestCountReturnsApproximateCount(t *testing.T) {
	var path, jql string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		var body struct {
			JQL string `json:"jql"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		jql = body.JQL
		fmt.Fprint(w, `{"count":17}`)
	}))
	defer srv.Close()

	n, err := testClient(srv).count(context.Background(), `status = "Waiting for support"`)
	if err != nil {
		t.Fatal(err)
	}
	if n != 17 || path != "POST /rest/api/3/search/approximate-count" || jql != `status = "Waiting for support"` {
		t.Errorf("count = %d from %s with %q", n, path, jql)
	}
}

func TestRateLimitBecomesAPIError(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		header string
		min    time.Duration
		max    time.Duration
	}{
		{"7", 7 * time.Second, 7 * time.Second},
		{now.Add(90 * time.Second).UTC().Format(http.TimeFormat), 80 * time.Second, 91 * time.Second},
		{"", 0, 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.header != "" {
				w.Header().Set("Retry-After", tc.header)
			}
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"errorMessages":["slow down, someone@example.com"]}`)
		}))
		_, err := testClient(srv).count(context.Background(), "project = OPS")
		srv.Close()

		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
			t.Fatalf("Retry-After %q: err = %v, want an APIError 429", tc.header, err)
		}
		if apiErr.RetryAfter < tc.min || apiErr.RetryAfter > tc.max {
			t.Errorf("Retry-After %q: wait %v, want %v to %v", tc.header, apiErr.RetryAfter, tc.min, tc.max)
		}
		if strings.Contains(err.Error(), "slow down") || strings.Contains(err.Error(), testEmail) {
			t.Errorf("error %q holds the response body", err)
		}
	}
}

func TestBadJSONIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html>`)
	}))
	defer srv.Close()
	if _, err := keys(t, testClient(srv), "project = OPS"); err == nil {
		t.Error("a non-JSON answer was taken")
	}
}
