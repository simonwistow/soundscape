package betterstack

import (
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

// maxPages bounds how far list follows pagination.next.
const maxPages = 200

// Client talks to Better Stack's Uptime API. Its String never shows the
// token.
type Client struct {
	BaseURL string
	Token   string
	// Team is sent as team_id, which a global token that reaches several
	// teams needs.
	Team string
	HTTP *http.Client
}

func NewClient(baseURL, token, team string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		Team:    team,
		HTTP:    &http.Client{Timeout: 15 * time.Second},
	}
}

func (c Client) String() string {
	if c.Team != "" {
		return fmt.Sprintf("betterstack %s (team %s)", c.BaseURL, c.Team)
	}
	return "betterstack " + c.BaseURL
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

type page struct {
	Data       []json.RawMessage `json:"data"`
	Pagination struct {
		Next *string `json:"next"`
	} `json:"pagination"`
}

// list GETs path with q, calling fn for each item of data, and follows
// pagination.next until it's null.
func (c *Client) list(ctx context.Context, path string, q url.Values, fn func(raw json.RawMessage) error) error {
	base, err := url.Parse(c.BaseURL)
	if err != nil {
		return fmt.Errorf("base URL: %w", err)
	}
	next := c.endpoint(path, q)

	for range maxPages {
		var p page
		if err := c.get(ctx, next, &p); err != nil {
			return err
		}
		for _, raw := range p.Data {
			if err := fn(raw); err != nil {
				return err
			}
		}
		if p.Pagination.Next == nil || *p.Pagination.Next == "" {
			return nil
		}
		u, err := url.Parse(*p.Pagination.Next)
		if err != nil {
			return fmt.Errorf("pagination.next isn't a URL")
		}
		// The token goes only to the host it was given for.
		if u.Scheme != base.Scheme || u.Host != base.Host {
			return fmt.Errorf("refusing pagination.next on another host (%s://%s)", u.Scheme, u.Host)
		}
		// Keep team_id on every page, whatever next says.
		if c.Team != "" {
			nq := u.Query()
			nq.Set("team_id", c.Team)
			u.RawQuery = nq.Encode()
		}
		next = u.String()
	}
	return fmt.Errorf("more than %d pages", maxPages)
}

func (c *Client) get(ctx context.Context, u string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")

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

// endpoint is the first request's URL: path and q on the base, with team_id.
func (c *Client) endpoint(path string, q url.Values) string {
	out := url.Values{}
	for k, v := range q {
		out[k] = append([]string(nil), v...)
	}
	if c.Team != "" {
		out.Set("team_id", c.Team)
	}
	if len(out) == 0 {
		return c.BaseURL + path
	}
	return c.BaseURL + path + "?" + out.Encode()
}
