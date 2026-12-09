package sentry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Sentry asks API clients for a descriptive User-Agent, as Wikimedia does.
const userAgent = "soundscape (https://github.com/simonwistow/soundscape)"

// maxBody bounds how much of a response is read.
const maxBody = 4 << 20

// response is the part of an events-timeseries response this source uses.
type response struct {
	TimeSeries []series `json:"timeSeries"`
	Meta       struct {
		Ingestion struct {
			Status          string  `json:"status"`
			DelaySeconds    float64 `json:"delaySeconds"`
			CompleteThrough float64 `json:"completeThrough"` // Unix milliseconds, with a fraction
		} `json:"ingestion"`
	} `json:"meta"`
}

type series struct {
	YAxis  string  `json:"yAxis"`
	Values []value `json:"values"`
	Meta   struct {
		ValueUnit string  `json:"valueUnit"`
		ValueType string  `json:"valueType"`
		Interval  float64 `json:"interval"` // milliseconds, as the bucket timestamps are
	} `json:"meta"`
}

type value struct {
	Timestamp  float64  `json:"timestamp"` // Unix milliseconds
	Value      *float64 `json:"value"`
	Incomplete bool     `json:"incomplete"`
}

// How a series becomes a metric.
type kind int

const (
	rate     kind = iota // a count(), as a per-second rate
	duration             // milliseconds, converted from seconds if need be
	plain                // as returned
)

type axis struct {
	yAxis, metric string
	kind          kind
}

type query struct {
	dataset, query string
	axes           []axis
}

// queries are one poll's requests, made in this order.
var queries = []query{
	{"spans", "is_transaction:true", []axis{
		{"count()", "transactions", rate},
		{"p95(span.duration)", "p95_ms", duration},
		{"failure_rate()", "failure_rate", plain},
	}},
	{"spans", "", []axis{{"count()", "spans", rate}}},
	{"errors", "", []axis{{"count()", "errors", rate}}},
}

// statusError is a response other than 200.
type statusError struct {
	Status int
	Detail string
}

func (e *statusError) Error() string {
	msg := fmt.Sprintf("Sentry returned HTTP %d %s", e.Status, http.StatusText(e.Status))
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

// fetch makes one events-timeseries request.
func (s *Source) fetch(ctx context.Context, q query) (response, http.Header, error) {
	params := url.Values{
		"dataset":     {q.dataset},
		"statsPeriod": {"10m"},
		"interval":    {"1m"},
	}
	if q.query != "" {
		params.Set("query", q.query)
	}
	for _, a := range q.axes {
		params.Add("yAxis", a.yAxis)
	}
	for _, p := range s.Projects {
		params.Add("project", p)
	}
	for _, e := range s.Environments {
		params.Add("environment", e)
	}
	var r response
	h, err := s.get(ctx, "events-timeseries", params, &r)
	return r, h, err
}

// get makes one request to an organisation endpoint and decodes its JSON
// into v.
func (s *Source) get(ctx context.Context, endpoint string, params url.Values, v any) (http.Header, error) {
	u := s.BaseURL + "/api/0/organizations/" + url.PathEscape(s.Org) + "/" + endpoint + "/?" + params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	client := s.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.Header, err
	}
	if resp.StatusCode != http.StatusOK {
		return resp.Header, &statusError{Status: resp.StatusCode, Detail: detail(body)}
	}
	if err := json.Unmarshal(body, v); err != nil {
		return resp.Header, fmt.Errorf("decoding Sentry's response: %w", err)
	}
	return resp.Header, nil
}

// detail is an error body's detail field, if it has a string one.
func detail(body []byte) string {
	var e struct {
		Detail json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	var d string
	if json.Unmarshal(e.Detail, &d) != nil {
		return ""
	}
	return d
}

// poll makes the three requests one after another, stopping at the first
// that fails. The header is the last response's, for its rate limits.
func (s *Source) poll(ctx context.Context) ([]response, http.Header, error) {
	out := make([]response, 0, len(queries))
	var h http.Header
	for _, q := range queries {
		r, hdr, err := s.fetch(ctx, q)
		if hdr != nil {
			h = hdr
		}
		if err != nil {
			return nil, h, err
		}
		out = append(out, r)
	}
	return out, h, nil
}

// statusOf is a failed poll's HTTP status, or 0 for a network error.
func statusOf(err error) int {
	var se *statusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// fatalAtStartup says whether a status means the source is set up wrong,
// rather than Sentry having a bad moment.
func fatalAtStartup(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return true
	}
	return false
}

// state is the values the last good polls left, for every tick to emit.
type state struct {
	verbose bool
	values  map[string]float64
	// ends is when each metric's newest complete bucket ended, in Unix
	// seconds, for stale_s.
	ends   map[string]float64
	ingest float64
	status string
	logged map[string]bool
	// polledAt is when the last good events poll came back; zero before
	// the first.
	polledAt time.Time
}

func newState(verbose bool) *state {
	return &state{
		verbose: verbose,
		values:  make(map[string]float64),
		ends:    make(map[string]float64),
		status:  "healthy",
		logged:  make(map[string]bool),
	}
}

// once logs a message the first time key is seen.
func (st *state) once(key, format string, args ...any) {
	if st.logged[key] {
		return
	}
	st.logged[key] = true
	log.Printf(format, args...)
}

// update applies one poll's responses, one per query.
func (st *state) update(resps []response) {
	ingest, status := 0.0, ""
	for i, r := range resps {
		for _, a := range queries[i].axes {
			st.apply(a, r)
		}
		ing := r.Meta.Ingestion
		ingest = math.Max(ingest, ing.DelaySeconds)
		if ing.Status != "" && (status == "" || ing.Status != "healthy") {
			status = ing.Status
		}
	}
	st.ingest = ingest
	if status != "" && status != st.status {
		if status != "healthy" {
			log.Printf("sentry: ingestion is %s (%.0fs behind)", status, ingest)
		} else {
			log.Printf("sentry: ingestion is healthy again")
		}
		st.status = status
	}
}

// apply takes one axis's value from a response, holding the last one when
// it has no complete bucket.
func (st *state) apply(a axis, r response) {
	var s *series
	for i := range r.TimeSeries {
		if r.TimeSeries[i].YAxis == a.yAxis {
			s = &r.TimeSeries[i]
			break
		}
	}
	if s == nil {
		if a.kind == rate {
			st.once("empty:"+a.metric, "sentry: no %s series for %s; taking it as 0", a.yAxis, a.metric)
			st.values[a.metric] = 0
		}
		return
	}
	if a.metric == "failure_rate" && st.verbose {
		st.once("units:"+a.metric, "sentry: failure_rate() is a %s in %q", s.Meta.ValueType, s.Meta.ValueUnit)
	}

	newest := -1
	for i, v := range s.Values {
		if !v.Incomplete && (newest < 0 || v.Timestamp > s.Values[newest].Timestamp) {
			newest = i
		}
	}
	if newest < 0 {
		return // no new data
	}
	b := s.Values[newest]
	v := 0.0
	if b.Value != nil {
		v = *b.Value
	}

	interval := s.Meta.Interval / 1000 // seconds
	if interval <= 0 {
		st.once("interval:"+a.metric, "sentry: %s came with no interval; taking it as 60s", a.metric)
		interval = 60
	}
	switch a.kind {
	case rate:
		v /= interval
	case duration:
		if s.Meta.ValueUnit == "second" {
			v *= 1000
		}
	}
	st.values[a.metric] = v
	st.ends[a.metric] = b.Timestamp/1000 + interval
}

// polled notes a good events poll at now, for poll_age_s.
func (st *state) polled(now time.Time) { st.polledAt = now }

// metrics is one tick's worth: the held values, ingest_delay_s once a poll
// has run, and stale_s, how long ago the oldest of the newest complete
// buckets ended.
func (st *state) metrics(now time.Time) map[string]float64 {
	m := make(map[string]float64, len(st.values)+2)
	for k, v := range st.values {
		m[k] = v
	}
	m["ingest_delay_s"] = st.ingest
	oldest := math.Inf(1)
	for _, e := range st.ends {
		oldest = math.Min(oldest, e)
	}
	if !math.IsInf(oldest, 1) {
		m["stale_s"] = float64(now.UnixMilli())/1000 - oldest
	}
	if !st.polledAt.IsZero() {
		m["poll_age_s"] = max(0, now.Sub(st.polledAt).Seconds())
	}
	return m
}

const (
	maxDelay       = 5 * time.Minute
	rateLimitWait  = time.Minute
	nearlyLimited  = 3
	headerRemains  = "X-Sentry-Rate-Limit-Remaining"
	headerResetsAt = "X-Sentry-Rate-Limit-Reset"
)

// nextDelay is how long to wait before the next poll, given how the last
// one went: status is its HTTP status (0 for a network error), h its
// headers and failures how many polls in a row failed before it.
func nextDelay(status int, h http.Header, failures int, now time.Time, base time.Duration, jitter func() float64) time.Duration {
	untilReset := func() (time.Duration, bool) {
		reset, err := strconv.ParseInt(h.Get(headerResetsAt), 10, 64)
		if err != nil {
			return 0, false
		}
		d := time.Unix(reset, 0).Sub(now)
		return d, d > 0
	}
	backoff := func() time.Duration {
		d := base
		for range failures {
			if d >= maxDelay {
				break
			}
			d *= 2
		}
		return min(d, maxDelay)
	}

	switch {
	case status == http.StatusOK:
		if remaining, err := strconv.Atoi(h.Get(headerRemains)); err == nil && remaining < nearlyLimited {
			if d, ok := untilReset(); ok {
				return max(base, min(d, max(base, maxDelay)))
			}
		}
		return base
	case status == http.StatusTooManyRequests:
		if d, ok := untilReset(); ok {
			return min(d, maxDelay)
		}
		return rateLimitWait
	case status == 0 || status >= 500:
		if jitter == nil {
			jitter = func() float64 { return 0.8 + 0.4*rand.Float64() }
		}
		return time.Duration(float64(backoff()) * jitter())
	default:
		return backoff()
	}
}
