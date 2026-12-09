package sentry

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sync"
)

// Monitor lists are read a page of 100 at a time, up to 10 pages.
const (
	perPage  = 100
	maxPages = 10
)

// Sentry's uptime status for a monitor that is failing.
const uptimeFailed = 2

// uptimeDown counts the uptime monitors that are on and failing.
func (s *Source) uptimeDown(ctx context.Context) (float64, error) {
	n := 0
	err := list(ctx, s, "uptime", func(page *[]struct {
		Status       string `json:"status"`
		UptimeStatus int    `json:"uptimeStatus"`
	}) {
		for _, m := range *page {
			if m.Status == "active" && m.UptimeStatus == uptimeFailed {
				n++
			}
		}
	})
	return float64(n), err
}

// cronsFailing counts the environments of cron monitors that are in
// error, leaving out disabled monitors and muted monitors or environments.
func (s *Source) cronsFailing(ctx context.Context) (float64, error) {
	n := 0
	err := list(ctx, s, "monitors", func(page *[]struct {
		Status       string `json:"status"`
		IsMuted      bool   `json:"isMuted"`
		Environments []struct {
			Status  string `json:"status"`
			IsMuted bool   `json:"isMuted"`
		} `json:"environments"`
	}) {
		for _, m := range *page {
			if m.Status != "active" || m.IsMuted {
				continue
			}
			for _, e := range m.Environments {
				if e.Status == "error" && !e.IsMuted {
					n++
				}
			}
		}
	})
	return float64(n), err
}

// list fetches every page of an organisation endpoint, up to maxPages,
// with the source's project= and environment=, and hands each to add.
func list[T any](ctx context.Context, s *Source, endpoint string, add func(*T)) error {
	cursor := ""
	for range maxPages {
		params := url.Values{"per_page": {fmt.Sprint(perPage)}}
		for _, p := range s.Projects {
			params.Add("project", p)
		}
		for _, e := range s.Environments {
			params.Add("environment", e)
		}
		if cursor != "" {
			params.Set("cursor", cursor)
		}
		var page T
		h, err := s.get(ctx, endpoint, params, &page)
		if err != nil {
			return err
		}
		add(&page)
		var more bool
		if cursor, more = nextCursor(h); !more {
			return nil
		}
	}
	return nil
}

var (
	linkPart  = regexp.MustCompile(`<[^>]*>([^<]*)`)
	linkParam = regexp.MustCompile(`([a-z]+)="([^"]*)"`)
)

// nextCursor reads Sentry's Link header for the next page's cursor, and
// whether it has results. Only the cursor is used, never the link's URL,
// so the token goes nowhere else.
func nextCursor(h http.Header) (string, bool) {
	for _, part := range linkPart.FindAllStringSubmatch(h.Get("Link"), -1) {
		params := map[string]string{}
		for _, p := range linkParam.FindAllStringSubmatch(part[1], -1) {
			params[p[1]] = p[2]
		}
		if params["rel"] == "next" {
			return params["cursor"], params["results"] == "true" && params["cursor"] != ""
		}
	}
	return "", false
}

// pollMonitors polls uptime_down and crons_failing into st, best-effort,
// as the package doc describes. It takes mu only to update st.
func (s *Source) pollMonitors(ctx context.Context, st *state, mu *sync.Mutex) {
	for _, l := range []struct {
		metric string
		poll   func(context.Context) (float64, error)
	}{
		{"uptime_down", s.uptimeDown},
		{"crons_failing", s.cronsFailing},
	} {
		v, err := l.poll(ctx)
		if ctx.Err() != nil {
			return
		}
		mu.Lock()
		if err != nil {
			st.once(fmt.Sprintf("monitors:%s:%d", l.metric, statusOf(err)),
				"sentry: polling for %s: %v; holding its last value (logged once for each status)", l.metric, err)
		} else {
			st.values[l.metric] = v
		}
		mu.Unlock()
	}
}
