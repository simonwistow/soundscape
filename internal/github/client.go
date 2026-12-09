package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// maxBody bounds a response, cached copies included.
	maxBody = 8 << 20
	// limitWait is how long to wait after a rate limit that doesn't say,
	// as GitHub's best practices ask.
	limitWait = time.Minute
)

// Client talks to GitHub's REST API. Its String never shows the token.
//
// Every GET is conditional: it sends the ETag of the last 200 for the
// same URL, and a 304, which costs no rate limit, gives back that
// answer again.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client

	now func() time.Time // for tests

	mu    sync.Mutex
	cache map[string]cached
	// resetAt is when the rate limit resets, once an answer said no
	// requests are left.
	resetAt time.Time
}

type cached struct {
	etag string
	body []byte
}

func NewClient(baseURL, token string) *Client {
	c := &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		cache:   map[string]cached{},
	}
	c.HTTP = &http.Client{Timeout: 15 * time.Second, CheckRedirect: sameHost}
	return c
}

func (c *Client) String() string { return "github " + c.BaseURL }

// sameHost follows a redirect only on the host the token was given for.
func sameHost(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host {
		return fmt.Errorf("refusing a redirect to another host (%s://%s)", req.URL.Scheme, req.URL.Host)
	}
	return nil
}

// APIError is a response other than 200 or 304. It never holds the body,
// which could echo something sensitive into a log.
type APIError struct {
	Status int
	// RetryAfter is the least time to wait before asking again.
	RetryAfter time.Duration
	// RateLimited says GitHub turned the request away for its rate
	// limits, rather than for what it asked.
	RateLimited bool
}

func (e *APIError) Error() string {
	if e.RateLimited {
		return fmt.Sprintf("HTTP %d %s (rate limited for %s)", e.Status, http.StatusText(e.Status), e.RetryAfter.Round(time.Second))
	}
	return fmt.Sprintf("HTTP %d %s", e.Status, http.StatusText(e.Status))
}

// run is the part of a workflow run the source uses.
type run struct {
	ID         int64     `json:"id"`
	WorkflowID int64     `json:"workflow_id"`
	Name       string    `json:"name"`
	HeadBranch string    `json:"head_branch"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	RunAttempt int       `json:"run_attempt"`
	CreatedAt  time.Time `json:"created_at"`
	// UpdatedAt is when it last changed: for a finished run, about when
	// it finished.
	UpdatedAt time.Time `json:"updated_at"`
	// HeadRepository is where the run's commit came from: a fork's for
	// a pull request from one.
	HeadRepository struct {
		FullName string `json:"full_name"`
	} `json:"head_repository"`
}

// builds says whether r is a build of repo's own branch. A pull request
// from a fork lists under the fork's branch name, which may well be the
// watched one, but isn't a build of the repo's branch. A run with no
// head repository is taken as the repo's own.
func (r run) builds(repo string) bool {
	head := r.HeadRepository.FullName
	return head == "" || strings.EqualFold(head, repo)
}

// runs GETs one page of a repo's workflow runs, newest first.
func (c *Client) runs(ctx context.Context, r Repo, q url.Values) ([]run, error) {
	var page struct {
		WorkflowRuns []run `json:"workflow_runs"`
	}
	if err := c.get(ctx, "/repos/"+r.FullName()+"/actions/runs", q, &page); err != nil {
		return nil, err
	}
	return page.WorkflowRuns, nil
}

// defaultBranch reads a repo's default branch.
func (c *Client) defaultBranch(ctx context.Context, r Repo) (string, error) {
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.get(ctx, "/repos/"+r.FullName(), nil, &repo); err != nil {
		return "", err
	}
	if repo.DefaultBranch == "" {
		return "", fmt.Errorf("%s has no default branch; name one with branch=", r.FullName())
	}
	return repo.DefaultBranch, nil
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// pause is how long until the rate limit resets, if an answer said none
// was left, and 0 otherwise.
func (c *Client) pause() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return max(0, c.resetAt.Sub(c.clock()))
}

func (c *Client) get(ctx context.Context, path string, q url.Values, into any) error {
	u := c.BaseURL + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	c.mu.Lock()
	prev, hasPrev := c.cache[u]
	c.mu.Unlock()
	if hasPrev {
		req.Header.Set("If-None-Match", prev.etag)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	now := c.clock()
	c.noteLimit(resp.Header, now)

	var body []byte
	switch {
	case resp.StatusCode == http.StatusNotModified && hasPrev:
		body = prev.body
	case resp.StatusCode == http.StatusOK:
		body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		if err != nil {
			return err
		}
		if len(body) > maxBody {
			return fmt.Errorf("response over %d bytes", maxBody)
		}
		if etag := resp.Header.Get("ETag"); etag != "" {
			c.mu.Lock()
			c.cache[u] = cached{etag: etag, body: body}
			c.mu.Unlock()
		}
	default:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return limitError(resp.StatusCode, resp.Header, msg, now)
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(into); err != nil {
		return fmt.Errorf("decoding the response: %w", err)
	}
	return nil
}

// noteLimit remembers when the rate limit resets once none is left.
func (c *Client) noteLimit(h http.Header, now time.Time) {
	if h.Get("X-RateLimit-Remaining") != "0" {
		return
	}
	if reset := parseReset(h.Get("X-RateLimit-Reset")); reset.After(now) {
		c.mu.Lock()
		c.resetAt = reset
		c.mu.Unlock()
	}
}

// limitError is the error for a refused request. Following GitHub's
// advice: retry-after says how long to wait; failing that, no requests
// left waits until the reset; failing that, a 403 or 429 waits a minute.
// A 403 with none of those is probably a missing permission, unless its
// message says it's a secondary rate limit, which may come without
// either header.
func limitError(status int, h http.Header, body []byte, now time.Time) *APIError {
	e := &APIError{Status: status}
	if d := parseRetryAfter(h.Get("Retry-After"), now); d > 0 {
		e.RetryAfter, e.RateLimited = d, true
		return e
	}
	if h.Get("X-RateLimit-Remaining") == "0" {
		if reset := parseReset(h.Get("X-RateLimit-Reset")); reset.After(now) {
			e.RetryAfter, e.RateLimited = reset.Sub(now), true
			return e
		}
	}
	switch status {
	case http.StatusTooManyRequests:
		e.RetryAfter, e.RateLimited = limitWait, true
	case http.StatusForbidden:
		e.RetryAfter = limitWait
		e.RateLimited = bytes.Contains(bytes.ToLower(body), []byte("secondary rate limit"))
	}
	return e
}

// parseReset reads X-RateLimit-Reset, in Unix seconds.
func parseReset(v string) time.Time {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

// parseRetryAfter reads delta-seconds or an HTTP-date; anything else, or
// a time already past, is 0.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil {
		if n < 0 {
			return 0
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}
