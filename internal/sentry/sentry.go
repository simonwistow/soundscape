// Package sentry is a metrics source that polls Sentry's events API
// (GET /api/0/organizations/ORG/events-timeseries/) for an organisation's
// traffic, errors and latency. It needs a token with org:read; EU
// organisations use https://de.sentry.io, the default.
//
// Each poll asks for the last ten minutes in one-minute buckets and takes
// the newest bucket Sentry says is complete, so the numbers run a minute
// or two behind. Between polls every tick repeats the last good values:
//
//	transactions    transactions a second
//	spans           spans a second
//	errors          error events a second
//	p95_ms          95th percentile transaction duration, in milliseconds
//	failure_rate    the share of transactions that failed, as Sentry gives it
//	ingest_delay_s  how far behind Sentry says its ingestion is
//	stale_s         how long ago the newest complete bucket ended; it rises
//	                when polls fail or Sentry's data stops moving
//	poll_age_s      seconds since the last good events poll
//
// With listen= the source also serves POST /webhook for an internal
// integration's webhooks, checked against SENTRY_CLIENT_SECRET. Webhooks
// are org-wide: project= and environment= filter only the polled values.
// Counts are flushed every tick as per-second rates, and left out while
// zero:
//
//	issues_new           new issues
//	issues_regressed     resolved issues that came back
//	issues_escalating    issues Sentry marked as escalating
//	issues_resolved      issues resolved
//	uptime_failures      uptime monitors that found a site down, or down
//	                     again
//	uptime_recoveries    uptime monitors that found it up again
//	cron_failures        cron monitors that missed or failed a check-in,
//	                     and error events whose title says a scheduled
//	                     command failed (Laravel's "Scheduled command
//	                     [...] failed with exit code [1]")
//	error_events         error events, from the error resource
//	error_events_LEVEL   the same for each of fatal, error, warning, info
//	                     and debug
//	error_events_unhandled  error events with an exception the app didn't
//	                     catch (a mechanism with handled false)
//	upstream_failures    error events whose title says a call to another
//	                     service failed after retries ("failed after 3
//	                     attempts")
//	upstream_attempts    the attempts those calls made, up to 20 each
//	timeouts             error events whose title says something timed out
//	event_alerts         issue alert rules that fired
//
// The issues_ rates leave out issues in the outage category, which uptime
// and cron monitors raise, as those count in uptime_failures,
// uptime_recoveries and cron_failures instead.
//
// Two more levels are polled from the uptime and cron monitors after each
// good events poll, and need no webhooks. They are polled in the
// background, so a slow monitor endpoint never delays a tick or an events
// poll. They are best-effort: a failure
// is logged once for each status and holds the last value, and a level is
// left out until its first good poll:
//
//	uptime_down    uptime monitors that are on and failing, from the
//	               experimental /uptime/ endpoint
//	crons_failing  cron monitor environments in error, leaving out
//	               disabled monitors and muted monitors or environments
//
// Two levels are emitted on every tick while webhooks are on, even at 0.
// They count the metric alerts open now, and start at 0 on a restart; an
// alert not heard of for six hours is dropped:
//
//	alerts_critical  metric alerts at critical
//	alerts_warning   metric alerts at warning
package sentry

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// Metrics names every metric the source can emit, as the package doc
// describes them.
var Metrics = []string{
	"transactions", "spans", "errors", "p95_ms", "failure_rate", "ingest_delay_s", "stale_s", "poll_age_s",
	"issues_new", "issues_regressed", "issues_escalating", "issues_resolved",
	"error_events", "error_events_fatal", "error_events_error", "error_events_warning",
	"error_events_info", "error_events_debug", "error_events_unhandled", "event_alerts",
	"upstream_failures", "upstream_attempts", "timeouts",
	"uptime_failures", "uptime_recoveries", "cron_failures",
	"alerts_critical", "alerts_warning", "uptime_down", "crons_failing",
}

// Source polls Sentry every Interval and emits the values it holds once a
// second.
type Source struct {
	BaseURL      string
	Org          string
	Token        string
	Projects     []string
	Environments []string
	Interval     time.Duration
	// Listen is the address for Sentry's webhooks; "" leaves them off.
	Listen  string
	Verbose bool
	HTTP    *http.Client

	secret string // SENTRY_CLIENT_SECRET, for webhooks
	now    func() time.Time
	tick   time.Duration
	jitter func() float64
	// listening, if set, is told the webhook server's address.
	listening func(net.Addr)
	// events, if set, hears each webhook event once, as it arrived.
	events source.EmitEvent
}

// Events sends each event a webhook brings to f, as well as counting it
// in the rates.
func (s *Source) Events(f source.EmitEvent) { s.events = f }

const startupHint = "check the token's org:read scope, the organisation slug and url= (EU orgs use https://de.sentry.io)"

func (s *Source) Run(ctx context.Context, emit source.Emit) error {
	if s.HTTP == nil {
		s.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.tick <= 0 {
		s.tick = time.Second
	}
	if s.Interval <= 0 {
		s.Interval = defaultInterval
	}

	// Bind first, so a taken address ends the run before any polling.
	// Webhooks count from here, so the first flush spreads whatever came
	// in during startup over the whole of it.
	last := s.now()
	var hooks *webhooks
	if s.Listen != "" {
		l, err := net.Listen("tcp", s.Listen)
		if err != nil {
			return fmt.Errorf("sentry: webhook listener: %w", err)
		}
		hooks = newWebhooks(s.secret, s.now)
		stop := serve(l, hooks)
		defer stop()
		if s.listening != nil {
			s.listening(l.Addr())
		}
	}

	st := newState(s.Verbose)

	// One good poll before the first tick, so the source never starts by
	// sounding quiet. A setup mistake ends the run; anything else retries.
	delay, err := s.startup(ctx, st)
	if err != nil {
		return err
	}
	var mu sync.Mutex

	// The monitors are polled in the background, one poll at a time, so a
	// slow monitor endpoint holds up neither a tick nor the events polls.
	// A poll asked for while one runs is merged into the next.
	monitors := make(chan struct{}, 1)
	monitors <- struct{}{}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-monitors:
				s.pollMonitors(ctx, st, &mu)
			}
		}
	}()
	go func() {
		defer wg.Done()
		s.poller(ctx, st, &mu, delay, monitors)
	}()
	defer wg.Wait()

	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			now := s.now()
			mu.Lock()
			m := st.metrics(now)
			mu.Unlock()
			var events []source.Event
			if hooks != nil {
				for k, v := range hooks.flush(now.Sub(last).Seconds()) {
					m[k] = v
				}
				for k, v := range hooks.levels() {
					m[k] = v
				}
				events = hooks.takeEvents()
			}
			last = now
			if s.Verbose {
				log.Printf("sentry: %v", m)
			}
			emit(now.Unix(), m)
			if s.events != nil {
				for _, ev := range events {
					s.events(ev)
				}
			}
		}
	}
}

// serve runs the webhook server on l until the returned func is called,
// which shuts it down and waits for it.
func serve(l net.Listener, h http.Handler) (stop func()) {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("sentry: webhook server: %v", err)
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("sentry: stopping the webhook server: %v", err)
		}
		<-done
	}
}

// startup polls until one succeeds, and returns how long to wait before
// the next.
func (s *Source) startup(ctx context.Context, st *state) (time.Duration, error) {
	for failures := 0; ; failures++ {
		resps, h, err := s.poll(ctx)
		if err == nil {
			st.update(resps)
			st.polled(s.now())
			return nextDelay(http.StatusOK, h, 0, s.now(), s.Interval, s.jitter), nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		status := statusOf(err)
		if fatalAtStartup(status) {
			return 0, fmt.Errorf("sentry: %w; %s", err, startupHint)
		}
		d := nextDelay(status, h, failures, s.now(), s.Interval, s.jitter)
		log.Printf("sentry: %v; trying again in %s", err, d.Round(time.Millisecond))
		if !sleep(ctx, d) {
			return 0, ctx.Err()
		}
	}
}

// poller polls every Interval, or later after a failure, until ctx ends.
// A failed poll leaves the held values as they were. After each good poll
// it asks for a monitor poll on monitors, without waiting for it.
func (s *Source) poller(ctx context.Context, st *state, mu *sync.Mutex, delay time.Duration, monitors chan<- struct{}) {
	failures := 0
	for sleep(ctx, delay) {
		resps, h, err := s.poll(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			delay = nextDelay(statusOf(err), h, failures, s.now(), s.Interval, s.jitter)
			failures++
			log.Printf("sentry: %v; holding the last values, trying again in %s", err, delay.Round(time.Millisecond))
			continue
		}
		failures = 0
		mu.Lock()
		st.update(resps)
		st.polled(s.now())
		mu.Unlock()
		select {
		case monitors <- struct{}{}:
		default:
		}
		delay = nextDelay(http.StatusOK, h, 0, s.now(), s.Interval, s.jitter)
	}
}

// sleep waits d, and reports false if ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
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

// PollAge reads a tick's poll_age_s, the time since the last good events
// poll. stale_s won't do: it follows the newest complete bucket, which
// lags by a minute or more even when every poll succeeds.
func (s *Source) PollAge(m map[string]float64) (time.Duration, bool) {
	v, ok := m["poll_age_s"]
	return time.Duration(v * float64(time.Second)), ok
}
