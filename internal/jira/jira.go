// Package jira is a metrics source fed by Jira Cloud, including Jira
// Service Management. It needs an account's email (JIRA_EMAIL) and API
// token (JIRA_API_TOKEN or --token), and a scope: projects=, or JQL in
// JIRA_JQL that names projects, since Jira refuses an unbounded search.
// It uses the enhanced search API (/rest/api/3/search/jql) and its
// approximate counts.
//
// It polls every interval (60s by default). The first poll only seeds:
// breaches and events from before launch aren't counted. A setup mistake
// at launch, such as rejected credentials or JQL Jira refuses, ends the
// run; any other failure is retried with backoff, never sooner than a
// 429's Retry-After.
//
// Levels, from the last good poll:
//
//	requests_waiting   issues in the waiting= status (Waiting for
//	                   support by default)
//	sla_breached_open  open issues whose latest cycle of an sla= field
//	                   (Time to resolution by default) missed its goal
//
// Per-second rates, over each tick:
//
//	issues_created       issues created
//	issues_transitioned  status changes
//	issues_commented     comments added
//	issues_resolved      resolutions set
//	issues_reopened      resolutions cleared
//	sla_breached         issues newly in sla_breached_open
//	webhooks_received    authenticated webhook deliveries, retries too
//
// Diagnostics:
//
//	stale_s        seconds since the last good poll
//	poll_failures  polls failed in a row
//
// The five issue rates come from one place, so nothing counts twice.
// Without listen=, each poll searches for issues updated since the last
// good poll, with time to spare, and counts the changes and comments in
// them since launch; every event has a key, so overlapping polls count
// it once. With listen=, they come only from webhooks, and polls fetch
// just the levels and sla_breached. Webhooks are an admin webhook signed
// with JIRA_WEBHOOK_SECRET, or Jira Automation rules that send the
// secret in a header (see webhooks).
package jira

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// Metrics names every metric the source emits.
var Metrics = []string{
	"issues_created", "issues_transitioned", "issues_commented", "issues_resolved", "issues_reopened",
	"sla_breached", "webhooks_received",
	"requests_waiting", "sla_breached_open", "stale_s", "poll_failures",
}

// maxBackoff caps the wait after failed polls.
const maxBackoff = 5 * time.Minute

type Source struct {
	Client *Client
	// Scope is the JQL every query is limited to.
	Scope string
	// SLAs are the SLA fields whose breaches count, and Waiting the
	// status of requests waiting for support. Either may be empty.
	SLAs     []string
	Waiting  string
	Interval time.Duration
	Verbose  bool
	// Listen, if set, is the address to receive webhooks on, and Secret
	// the secret each delivery is checked against.
	Listen string
	Secret string

	// For tests: the clock, the emit tick, the wait between polls (false
	// once ctx is done) and the jitter, a number in [0,1).
	now    func() time.Time
	tick   time.Duration
	sleep  func(ctx context.Context, d time.Duration) bool
	jitter func() float64
	// listening, if set, is told the webhook server's address.
	listening func(net.Addr)
	// events, if set, hears each event once, with its time.
	events source.EmitEvent
}

// Events sends each ticket event, with when it happened, to f as well
// as counting it in the rates.
func (s *Source) Events(f source.EmitEvent) { s.events = f }

func (s *Source) String() string { return s.Client.String() }

func (s *Source) Run(ctx context.Context, emit source.Emit) error {
	now := s.now
	if now == nil {
		now = time.Now
	}
	tick := s.tick
	if tick <= 0 {
		tick = time.Second
	}

	st := newState()
	st.pollDelay, st.hookDelay = s.Interval+source.PollMargin, source.WebhookDelay
	if err := s.startup(ctx, st, now); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if s.Verbose {
		log.Printf("jira: polling %s every %s", s.Client, s.Interval)
	}

	var wg sync.WaitGroup
	defer wg.Wait()

	if s.Listen != "" {
		l, err := net.Listen("tcp", s.Listen)
		if err != nil {
			return fmt.Errorf("jira: webhook listener: %w", err)
		}
		if s.Verbose {
			log.Printf("jira: receiving webhooks on %s", l.Addr())
		}
		if s.listening != nil {
			s.listening(l.Addr())
		}
		hooks := newWebhooks(s.Secret, st, now, s.Verbose)
		wg.Go(func() { serve(ctx, l, hooks) })
	}

	wg.Go(func() { s.pollLoop(ctx, st, now) })

	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	last := now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			t := now()
			m := st.snapshot(t, t.Sub(last).Seconds())
			events := st.takeEvents()
			last = t
			emit(t.Unix(), m)
			if s.events != nil {
				for _, ev := range events {
					s.events(ev)
				}
			}
		}
	}
}

// startup polls until a poll succeeds, and seeds st with it, so the
// source never starts by sounding quiet. A setup mistake ends the run;
// anything else is retried with the same backoff as later polls.
func (s *Source) startup(ctx context.Context, st *state, now func() time.Time) error {
	sleep, jitter := s.timing()
	interval := max(s.Interval, minInterval)
	for failures := 1; ; failures++ {
		began := now()
		r, err := s.poll(ctx, 0)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			r.began = began
			st.apply(r, now())
			return nil
		}
		if setupError(err) {
			return fmt.Errorf("jira: %w", err)
		}
		wait := retryWait(err, interval, failures, jitter())
		log.Printf("jira: first poll failed (%d in a row): %v; retrying in %s", failures, err, wait.Round(time.Second))
		if !sleep(ctx, wait) {
			return ctx.Err()
		}
	}
}

// setupError says whether a failed poll means the source is set up
// wrong, such as a rejected token, JQL Jira refuses or a bad site,
// rather than Jira having a bad moment.
func setupError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return true
	}
	return false
}

// retryWait is the wait after failures failed polls in a row, ending
// with err.
func retryWait(err error, interval time.Duration, failures int, jitter float64) time.Duration {
	var retryAfter time.Duration
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		retryAfter = apiErr.RetryAfter
	}
	return backoff(interval, failures, retryAfter, jitter)
}

// timing is the wait and the jitter, or the tests' stand-ins for them.
func (s *Source) timing() (func(context.Context, time.Duration) bool, func() float64) {
	sleep, jitter := s.sleep, s.jitter
	if sleep == nil {
		sleep = sleepCtx
	}
	if jitter == nil {
		jitter = rand.Float64
	}
	return sleep, jitter
}

// pollLoop polls every interval, backing off after failures, until ctx
// is done.
func (s *Source) pollLoop(ctx context.Context, st *state, now func() time.Time) {
	sleep, jitter := s.timing()
	interval := max(s.Interval, minInterval)

	wait, failures := interval, 0
	for sleep(ctx, wait) {
		// While listening, the issue events come from webhooks alone.
		began, minutes := now(), 0
		if s.Listen == "" {
			minutes = windowMinutes(began.Sub(st.lastGoodAt()), interval)
		}
		r, err := s.poll(ctx, minutes)
		r.began = began
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			st.fail()
			wait = retryWait(err, interval, failures, jitter())
			log.Printf("jira: poll failed (%d in a row): %v; retrying in %s", failures, err, wait.Round(time.Second))
			continue
		}
		st.apply(r, now())
		if s.Verbose {
			log.Printf("jira: %d requests waiting for support, %d open SLA breaches", int(r.waiting), len(r.breached))
		}
		wait, failures = interval, 0
	}
}

// backoff is the wait after failures polls in a row: interval·2^failures
// with ±20% jitter, at most maxBackoff, and never less than a 429's
// Retry-After. jitter is in [0,1); 0.5 is none.
func backoff(interval time.Duration, failures int, retryAfter time.Duration, jitter float64) time.Duration {
	d := interval
	for range failures {
		if d >= maxBackoff {
			break
		}
		d *= 2
	}
	d = min(time.Duration(float64(d)*(0.8+0.4*jitter)), maxBackoff)
	return max(d, retryAfter)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// PollInterval is how often the source polls while all is well (see
// source.Polled).
func (s *Source) PollInterval() time.Duration { return max(s.Interval, minInterval) }

// PollAge reads a tick's stale_s, the time since the last good poll.
func (s *Source) PollAge(m map[string]float64) (time.Duration, bool) {
	v, ok := m["stale_s"]
	return time.Duration(v * float64(time.Second)), ok
}
