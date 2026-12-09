package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// jiraTime writes t as Jira does.
func jiraTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000-0700") }

type fixture struct {
	id        string
	created   time.Time
	histories []string
	comments  []string
	// historyTotal and commentTotal, if more than given, say there are
	// more to fetch.
	historyTotal, commentTotal int
}

func (f fixture) json() string {
	ht, ct := max(f.historyTotal, len(f.histories)), max(f.commentTotal, len(f.comments))
	return fmt.Sprintf(`{"id":%q,"key":"OPS-%s","fields":{"created":%q,"status":{"name":"Open"},"resolution":null,"comment":{"comments":[%s],"total":%d}},"changelog":{"startAt":0,"total":%d,"histories":[%s]}}`,
		f.id, f.id, jiraTime(f.created), strings.Join(f.comments, ","), ct, ht, strings.Join(f.histories, ","))
}

func statusChange(id string, at time.Time) string {
	return fmt.Sprintf(`{"id":%q,"created":%q,"items":[{"field":"status","fieldtype":"jira","from":"1","fromString":"Open","to":"3","toString":"In Progress"}]}`, id, jiraTime(at))
}

func resolutionChange(id string, at time.Time, from, to string) string {
	val := func(s string) string {
		if s == "" {
			return "null"
		}
		return fmt.Sprintf("%q", s)
	}
	return fmt.Sprintf(`{"id":%q,"created":%q,"items":[{"field":"resolution","fieldtype":"jira","from":%s,"fromString":%s,"to":%s,"toString":%s}]}`,
		id, jiraTime(at), val(from), val(from), val(to), val(to))
}

func commentAt(id string, at time.Time) string {
	return fmt.Sprintf(`{"id":%q,"created":%q,"body":{"type":"doc"}}`, id, jiraTime(at))
}

func decodeIssue(raw string) (issue, error) {
	var i issue
	err := json.Unmarshal([]byte(raw), &i)
	return i, err
}

// withIssues is a poll that found these issues.
func withIssues(t *testing.T, fs ...fixture) pollResult {
	t.Helper()
	r := levels(0)
	for _, f := range fs {
		i, err := decodeIssue(f.json())
		if err != nil {
			t.Fatal(err)
		}
		r.issues = append(r.issues, i)
	}
	return r
}

// seeded is a state seeded by a poll that began at t0.
func seeded() *state {
	st := newState()
	r := levels(0)
	r.began = t0
	st.apply(r, t0)
	return st
}

func TestPollCountsEvents(t *testing.T) {
	st := seeded()
	after := t0.Add(30 * time.Second)
	st.apply(withIssues(t,
		fixture{id: "1", created: after},
		fixture{id: "2", created: t0.Add(-time.Hour), histories: []string{statusChange("100", after)}, comments: []string{commentAt("500", after)}},
		fixture{id: "3", created: t0.Add(-time.Hour), histories: []string{resolutionChange("101", after, "", "10000")}},
		fixture{id: "4", created: t0.Add(-time.Hour), histories: []string{resolutionChange("102", after, "10000", "")}},
	), t0.Add(60*time.Second))
	m := st.snapshot(t0.Add(60*time.Second), 1)
	for k, want := range map[string]float64{"issues_created": 1, "issues_transitioned": 1, "issues_commented": 1, "issues_resolved": 1, "issues_reopened": 1} {
		if m[k] != want {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
}

func TestPollCountsEachEventOnce(t *testing.T) {
	st := seeded()
	after := t0.Add(30 * time.Second)
	r := withIssues(t, fixture{id: "2", created: after, histories: []string{statusChange("100", after)}, comments: []string{commentAt("500", after)}})
	st.apply(r, t0.Add(60*time.Second))
	st.snapshot(t0.Add(60*time.Second), 1)
	// The next poll's window overlaps, so it finds them all again.
	st.apply(r, t0.Add(120*time.Second))
	m := st.snapshot(t0.Add(120*time.Second), 1)
	for _, k := range []string{"issues_created", "issues_transitioned", "issues_commented"} {
		if m[k] != 0 {
			t.Errorf("%s counted again: %v", k, m[k])
		}
	}
}

func TestPollIgnoresEventsBeforeTheSeed(t *testing.T) {
	st := seeded()
	before := t0.Add(-10 * time.Second)
	st.apply(withIssues(t, fixture{id: "2", created: before, histories: []string{statusChange("100", before)}, comments: []string{commentAt("500", before)}}), t0.Add(60*time.Second))
	m := st.snapshot(t0.Add(60*time.Second), 1)
	for _, k := range []string{"issues_created", "issues_transitioned", "issues_commented"} {
		if m[k] != 0 {
			t.Errorf("%s counted from before the seed: %v", k, m[k])
		}
	}
}

// Nor does it count old events of an issue updated now, long after the
// seed, once their keys might have been forgotten.
func TestPollIgnoresOldEvents(t *testing.T) {
	st := seeded()
	later := t0.Add(48 * time.Hour)
	old := later.Add(-3 * time.Hour)
	st.apply(withIssues(t, fixture{id: "2", created: old, histories: []string{statusChange("100", old)}}), later)
	m := st.snapshot(later, 1)
	if m["issues_created"] != 0 || m["issues_transitioned"] != 0 {
		t.Errorf("old events counted: %v", m)
	}
}

func TestWindowMinutes(t *testing.T) {
	for _, tc := range []struct {
		since, interval time.Duration
		want            int
	}{
		{time.Minute, time.Minute, 3},
		{15 * time.Second, 15 * time.Second, 2},
		{5 * time.Minute, time.Minute, 7},
		{10 * time.Hour, time.Minute, maxWindow},
	} {
		if got := windowMinutes(tc.since, tc.interval); got != tc.want {
			t.Errorf("windowMinutes(%v, %v) = %d, want %d", tc.since, tc.interval, got, tc.want)
		}
	}
}

func TestPollSearchesRecentlyUpdated(t *testing.T) {
	f, c := newFake(t)
	src := testSource(c)
	src.sleep = fastSleep(nil)
	collect(t, src, func(ts []map[string]float64) bool {
		return slices.ContainsFunc(f.sent(), func(q string) bool { return kindOf(q) == "issues" })
	})
	var got string
	for _, q := range f.sent() {
		if kindOf(q) == "issues" {
			got = q
		}
	}
	if !strings.HasPrefix(got, `(project in ("OPS")) AND updated >= "-`) || !strings.HasSuffix(got, `m"`) {
		t.Errorf("issue search = %s", got)
	}
}

// A changelog or comments longer than the search gives are fetched in
// full, for that issue only.
func TestPollFetchesTruncatedChangelogAndComments(t *testing.T) {
	f, c := newFake(t)
	f.issues = []string{
		fixture{id: "7", created: t0, histories: []string{statusChange("1", t0)}, historyTotal: 3, comments: []string{commentAt("11", t0)}, commentTotal: 3}.json(),
		fixture{id: "8", created: t0}.json(),
	}
	f.changelogs = map[string][]string{"7": {statusChange("1", t0), statusChange("2", t0), statusChange("3", t0)}}
	f.comments = map[string][]string{"7": {commentAt("11", t0), commentAt("12", t0), commentAt("13", t0)}}
	src := testSource(c)
	src.SLAs, src.Waiting = nil, ""

	r, err := src.poll(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.issues) != 2 {
		t.Fatalf("%d issues, want 2", len(r.issues))
	}
	if h, c := r.issues[0].Changelog.Histories, r.issues[0].Fields.Comment.Comments; len(h) != 3 || len(c) != 3 || h[2].ID != "3" || c[2].ID != "13" {
		t.Errorf("issue 7 has %d histories and %d comments, want 3 of each", len(h), len(c))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.gets, "/rest/api/3/issue/7/changelog") || !slices.Contains(f.gets, "/rest/api/3/issue/7/comment") {
		t.Errorf("gets = %q", f.gets)
	}
	for _, g := range f.gets {
		if strings.Contains(g, "/8/") {
			t.Errorf("fetched %s for an issue that wasn't truncated", g)
		}
	}
}

func TestDecodeIssueTimes(t *testing.T) {
	i, err := decodeIssue(fixture{id: "1", created: t0}.json())
	if err != nil {
		t.Fatal(err)
	}
	if got := parseTime(i.Fields.Created); !got.Equal(t0) {
		t.Errorf("created = %v, want %v", got, t0)
	}
	if got := parseTime("2026-12-09T10:00:00.000+0100"); !got.Equal(t0.Add(-time.Hour)) {
		t.Errorf("an offset time = %v", got)
	}
}
