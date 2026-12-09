package jira

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
)

// pollResult is one poll's picture of the projects.
type pollResult struct {
	waiting  float64
	breached map[string]bool
	// issues are those updated in the poll's window, with their changes
	// and comments, when the poll counts events.
	issues []issue
	began  time.Time // when the poll's first call was made
}

// callError says which query of a poll failed, and what to do about the
// usual reasons.
type callError struct {
	what string
	err  error
}

func (e *callError) Error() string {
	var apiErr *APIError
	if errors.As(e.err, &apiErr) {
		switch apiErr.Status {
		case http.StatusBadRequest:
			return fmt.Sprintf("%s: Jira refused the JQL (%v); check projects= or JIRA_JQL, that sla= names SLA fields the projects have, and that waiting= names one of their statuses", e.what, e.err)
		case http.StatusUnauthorized:
			return fmt.Sprintf("%s: credentials rejected (%v); check JIRA_EMAIL and JIRA_API_TOKEN", e.what, e.err)
		case http.StatusForbidden:
			return fmt.Sprintf("%s: %v; the account lacks permission to search these projects", e.what, e.err)
		case http.StatusNotFound:
			return fmt.Sprintf("%s: %v; check the site, or url= for a scoped token", e.what, e.err)
		}
	}
	return fmt.Sprintf("%s: %v", e.what, e.err)
}

func (e *callError) Unwrap() error { return e.err }

// waitingJQL finds the requests waiting for support.
func (s *Source) waitingJQL() string {
	return "(" + s.Scope + ") AND status = " + quote(s.Waiting)
}

// slaJQL finds the open issues whose latest SLA cycle has missed its
// goal, for any of the SLA fields.
func (s *Source) slaJQL() string {
	conds := make([]string, len(s.SLAs))
	for i, f := range s.SLAs {
		conds[i] = quote(f) + " = breached()"
	}
	return "(" + s.Scope + ") AND resolution = EMPTY AND (" + strings.Join(conds, " OR ") + ")"
}

// maxWindow caps how far back, in minutes, a poll looks for updated
// issues. Events older than this are never counted.
const maxWindow = 60

// windowMinutes is how far back a poll looks for updated issues: from
// the last good poll, plus another interval to spare, and a minute for
// clocks that disagree.
func windowMinutes(since, interval time.Duration) int {
	n := int(math.Ceil((since + interval).Minutes())) + 1
	return min(n, maxWindow)
}

// issuesJQL finds the issues updated in the last minutes.
func (s *Source) issuesJQL(minutes int) string {
	return fmt.Sprintf(`(%s) AND updated >= "-%dm"`, s.Scope, minutes)
}

// issueFields are what an events poll asks for, besides the changelog.
var issueFields = []string{"created", "status", "resolution", "comment"}

// poll makes one poll's calls. With minutes over 0, it also fetches the
// issues updated in that many minutes, to count events from. It's all
// or nothing: any failure is returned and the partial picture dropped.
func (s *Source) poll(ctx context.Context, minutes int) (pollResult, error) {
	r := pollResult{breached: map[string]bool{}}

	if s.Waiting != "" {
		n, err := s.Client.count(ctx, s.waitingJQL())
		if err != nil {
			return pollResult{}, &callError{"counting requests waiting for support", err}
		}
		r.waiting = float64(n)
	}

	if len(s.SLAs) > 0 {
		err := s.Client.search(ctx, s.slaJQL(), []string{"key"}, "", func(i issue) error {
			if i.Key != "" {
				r.breached[i.Key] = true
			}
			return nil
		})
		if err != nil {
			return pollResult{}, &callError{"searching for SLA breaches", err}
		}
	}

	// With no level to fetch and no events to count, a poll would ask
	// Jira nothing. Count the scope instead, so startup still checks the
	// credentials, the site and the JQL, and a later failure still shows.
	if s.Waiting == "" && len(s.SLAs) == 0 && minutes == 0 {
		if _, err := s.Client.count(ctx, "("+s.Scope+")"); err != nil {
			return pollResult{}, &callError{"counting the projects' issues", err}
		}
	}

	if minutes > 0 {
		err := s.Client.search(ctx, s.issuesJQL(minutes), issueFields, "changelog", func(i issue) error {
			r.issues = append(r.issues, i)
			return nil
		})
		if err != nil {
			return pollResult{}, &callError{"searching for updated issues", err}
		}
		// A search gives only the latest changes and comments of an
		// issue with many; fetch the rest for those alone.
		for n := range r.issues {
			i := &r.issues[n]
			if i.Changelog.Total > len(i.Changelog.Histories) {
				h, err := s.Client.changelog(ctx, i.ID)
				if err != nil {
					return pollResult{}, &callError{"fetching an issue's changelog", err}
				}
				i.Changelog.Histories = h
			}
			if i.Fields.Comment.Total > len(i.Fields.Comment.Comments) {
				c, err := s.Client.comments(ctx, i.ID)
				if err != nil {
					return pollResult{}, &callError{"fetching an issue's comments", err}
				}
				i.Fields.Comment.Comments = c
			}
		}
	}
	return r, nil
}

// parseTime reads Jira's times, such as 2026-12-09T10:00:00.000+0000;
// anything else is the zero time.
func parseTime(v string) time.Time {
	for _, layout := range []string{"2006-01-02T15:04:05.000-0700", time.RFC3339Nano} {
		if t, err := time.Parse(layout, v); err == nil {
			return t
		}
	}
	return time.Time{}
}
