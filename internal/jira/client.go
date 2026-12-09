package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	searchPath = "/rest/api/3/search/jql"
	countPath  = "/rest/api/3/search/approximate-count"
	// pageSize is the most issues asked for in one page.
	pageSize = 100
	// maxPages bounds how far search follows nextPageToken.
	maxPages = 50
)

// Client talks to Jira Cloud's REST API with Basic auth, an account's
// email and API token. Its String never shows either.
type Client struct {
	BaseURL string
	Email   string
	Token   string
	HTTP    *http.Client
}

func NewClient(baseURL, email, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Email:   email,
		Token:   token,
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

// String names the site, without the path or anything else in the URL.
func (c Client) String() string {
	if u, err := url.Parse(c.BaseURL); err == nil && u.Host != "" {
		return "jira " + u.Host
	}
	return "jira"
}

// APIError is a response other than 200. It never holds the body, which
// could echo something sensitive into a log.
type APIError struct {
	Status     int
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("HTTP %d %s", e.Status, http.StatusText(e.Status))
}

// issue is the part of a search result the source uses.
type issue struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		Created string `json:"created"`
		Comment struct {
			Comments []comment `json:"comments"`
			Total    int       `json:"total"`
		} `json:"comment"`
	} `json:"fields"`
	Changelog struct {
		Total     int       `json:"total"`
		Histories []history `json:"histories"`
	} `json:"changelog"`
}

type comment struct {
	ID      string `json:"id"`
	Created string `json:"created"`
}

// history is one change to an issue, holding an item for each field.
type history struct {
	ID      string `json:"id"`
	Created string `json:"created"`
	Items   []struct {
		Field      string `json:"field"`
		From       string `json:"from"`
		FromString string `json:"fromString"`
		To         string `json:"to"`
		ToString   string `json:"toString"`
	} `json:"items"`
}

type searchRequest struct {
	JQL           string   `json:"jql"`
	Fields        []string `json:"fields"`
	Expand        string   `json:"expand,omitempty"`
	MaxResults    int      `json:"maxResults"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

// search runs jql through the enhanced search API, calling fn for each
// issue. It follows nextPageToken until there's none. isLast is ignored,
// as Jira doesn't always set it, and a token handed back unchanged ends
// the search rather than looping.
func (c *Client) search(ctx context.Context, jql string, fields []string, expand string, fn func(issue) error) error {
	req := searchRequest{JQL: jql, Fields: fields, Expand: expand, MaxResults: pageSize}
	for range maxPages {
		var page struct {
			Issues        []issue `json:"issues"`
			NextPageToken string  `json:"nextPageToken"`
		}
		if err := c.post(ctx, searchPath, req, &page); err != nil {
			return err
		}
		for _, i := range page.Issues {
			if err := fn(i); err != nil {
				return err
			}
		}
		if page.NextPageToken == "" || page.NextPageToken == req.NextPageToken {
			return nil
		}
		req.NextPageToken = page.NextPageToken
	}
	return fmt.Errorf("more than %d pages of issues; narrow the JQL", maxPages)
}

// count is Jira's approximate count of the issues jql matches.
func (c *Client) count(ctx context.Context, jql string) (int, error) {
	var out struct {
		Count int `json:"count"`
	}
	if err := c.post(ctx, countPath, map[string]string{"jql": jql}, &out); err != nil {
		return 0, err
	}
	return out.Count, nil
}

func (c *Client) post(ctx context.Context, path string, body, into any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, path, bytes.NewReader(b), into)
}

// changelog is every change to the issue with id, oldest first.
func (c *Client) changelog(ctx context.Context, id string) ([]history, error) {
	return listAll[history](ctx, c, "/rest/api/3/issue/"+url.PathEscape(id)+"/changelog", "values")
}

// comments is every comment on the issue with id, oldest first.
func (c *Client) comments(ctx context.Context, id string) ([]comment, error) {
	return listAll[comment](ctx, c, "/rest/api/3/issue/"+url.PathEscape(id)+"/comment", "comments")
}

// listAll GETs path a page at a time, by startAt, until it has total
// items of the list under key.
func listAll[T any](ctx context.Context, c *Client, path, key string) ([]T, error) {
	var out []T
	for range maxPages {
		var page map[string]json.RawMessage
		if err := c.get(ctx, fmt.Sprintf("%s?startAt=%d&maxResults=%d", path, len(out), pageSize), &page); err != nil {
			return nil, err
		}
		var items []T
		var total int
		if err := json.Unmarshal(page[key], &items); err != nil {
			return nil, fmt.Errorf("decoding %s: %w", key, err)
		}
		json.Unmarshal(page["total"], &total)
		out = append(out, items...)
		if len(items) == 0 || len(out) >= total {
			return out, nil
		}
	}
	return nil, fmt.Errorf("more than %d pages of %s", maxPages, key)
}

func (c *Client) get(ctx context.Context, path string, into any) error {
	return c.do(ctx, http.MethodGet, path, nil, into)
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, into any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.Email, c.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return &APIError{Status: resp.StatusCode, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		return fmt.Errorf("decoding the response: %w", err)
	}
	return nil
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
