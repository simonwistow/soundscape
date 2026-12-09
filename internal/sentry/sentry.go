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
//	error_events         error events, from the error resource
//	error_events_LEVEL   the same for each of fatal, error, warning, info
//	                     and debug
//	event_alerts         issue alert rules that fired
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
	"transactions", "spans", "errors", "p95_ms", "failure_rate", "ingest_delay_s", "stale_s",
	"issues_new", "issues_regressed", "issues_escalating", "issues_resolved",
	"error_events", "error_events_fatal", "error_events_error", "error_events_warning",
	"error_events_info", "error_events_debug", "event_alerts",
	"alerts_critical", "alerts_warning",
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
}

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
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.poller(ctx, st, &mu, delay)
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
			if hooks != nil {
				for k, v := range hooks.flush(now.Sub(last).Seconds()) {
					m[k] = v
				}
				for k, v := range hooks.levels() {
					m[k] = v
				}
			}
			last = now
			if s.Verbose {
				log.Printf("sentry: %v", m)
			}
			emit(now.Unix(), m)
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
// A failed poll leaves the held values as they were.
func (s *Source) poller(ctx context.Context, st *state, mu *sync.Mutex, delay time.Duration) {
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
		mu.Unlock()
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
