package betterstack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// statuses are the states a monitor or heartbeat can be in.
var statuses = []string{"up", "down", "validating", "paused", "pending", "maintenance"}

const (
	monitorsPath   = "/api/v4/monitors"
	heartbeatsPath = "/api/v4/heartbeats"
	incidentsPath  = "/api/v8/incidents"
)

// incident is the part of an incident the source uses.
type incident struct {
	id, status     string
	startedAt      time.Time
	acknowledgedAt time.Time
	resolvedAt     time.Time
}

// pollResult is one poll's picture of the account.
type pollResult struct {
	levels   map[string]float64
	open     map[string]incident
	resolved []incident // recent resolutions, newest first
	began    time.Time  // when the poll's first call was made
}

// callError says which call of a poll failed, and what to do about the
// usual reasons.
type callError struct {
	path string
	err  error
}

func (e *callError) Error() string {
	var apiErr *APIError
	if errors.As(e.err, &apiErr) {
		switch apiErr.Status {
		case http.StatusUnauthorized:
			return fmt.Sprintf("GET %s: token rejected; use an Uptime (Incidents) API token", e.path)
		case http.StatusForbidden:
			return fmt.Sprintf("GET %s: token lacks permission for %s", e.path, e.path)
		case http.StatusUnprocessableEntity:
			return fmt.Sprintf("GET %s: %v; a global token needs team=t123 (the team's ID)", e.path, e.err)
		}
	}
	return fmt.Sprintf("GET %s: %v", e.path, e.err)
}

func (e *callError) Unwrap() error { return e.err }

type item struct {
	ID         json.RawMessage `json:"id"`
	Attributes struct {
		Status         string `json:"status"`
		StartedAt      string `json:"started_at"`
		AcknowledgedAt string `json:"acknowledged_at"`
		ResolvedAt     string `json:"resolved_at"`
	} `json:"attributes"`
}

func (i item) id() string {
	var s string
	if json.Unmarshal(i.ID, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(i.ID)) // a number
}

func parseTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}
	}
	return t
}

// poll makes one poll's calls. It's all or nothing: any failure is
// returned and the partial picture dropped.
func (c *Client) poll(ctx context.Context) (pollResult, error) {
	r := pollResult{levels: map[string]float64{}, open: map[string]incident{}}

	for _, kind := range []struct{ name, path string }{
		{"monitors", monitorsPath},
		{"heartbeats", heartbeatsPath},
	} {
		r.levels[kind.name+"_total"] = 0
		for _, s := range statuses {
			r.levels[kind.name+"_"+s] = 0
		}
		err := c.list(ctx, kind.path, url.Values{"per_page": {"250"}}, func(raw json.RawMessage) error {
			var it item
			if err := json.Unmarshal(raw, &it); err != nil {
				return err
			}
			r.levels[kind.name+"_total"]++
			if _, ok := r.levels[kind.name+"_"+it.Attributes.Status]; ok && it.Attributes.Status != "total" {
				r.levels[kind.name+"_"+it.Attributes.Status]++
			}
			return nil
		})
		if err != nil {
			return pollResult{}, &callError{kind.path, err}
		}
	}

	toIncident := func(raw json.RawMessage) (incident, error) {
		var it item
		if err := json.Unmarshal(raw, &it); err != nil {
			return incident{}, err
		}
		return incident{
			id:             it.id(),
			status:         it.Attributes.Status,
			startedAt:      parseTime(it.Attributes.StartedAt),
			acknowledgedAt: parseTime(it.Attributes.AcknowledgedAt),
			resolvedAt:     parseTime(it.Attributes.ResolvedAt),
		}, nil
	}

	err := c.list(ctx, incidentsPath, url.Values{"resolved": {"false"}, "per_page": {"50"}}, func(raw json.RawMessage) error {
		i, err := toIncident(raw)
		if err == nil && i.id != "" {
			r.open[i.id] = i
		}
		return err
	})
	if err != nil {
		return pollResult{}, &callError{incidentsPath, err}
	}

	// Only the first page of recent resolutions: enough to catch what
	// resolved since the last poll.
	err = c.firstPage(ctx, incidentsPath, url.Values{"resolved": {"true"}, "sort": {"-resolved_at"}, "per_page": {"50"}}, func(raw json.RawMessage) error {
		i, err := toIncident(raw)
		if err == nil && i.id != "" {
			r.resolved = append(r.resolved, i)
		}
		return err
	})
	if err != nil {
		return pollResult{}, &callError{incidentsPath, err}
	}
	return r, nil
}

// firstPage is list for the first page only.
func (c *Client) firstPage(ctx context.Context, path string, q url.Values, fn func(json.RawMessage) error) error {
	var p page
	if err := c.get(ctx, c.endpoint(path, q), &p); err != nil {
		return err
	}
	for _, raw := range p.Data {
		if err := fn(raw); err != nil {
			return err
		}
	}
	return nil
}
