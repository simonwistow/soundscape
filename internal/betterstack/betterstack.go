// Package betterstack is a metrics source fed by Better Stack's Uptime
// API: how many monitors and heartbeats are in each state, how many
// incidents are open, and how often incidents start, are acknowledged,
// resolve and reopen.
//
// It polls every interval (30s by default). Events are found by diffing
// one poll against the last, so the first poll only seeds: incidents
// already open at launch aren't counted as starting. A setup mistake at
// launch, such as a rejected token, ends the run; any other failure is
// retried with backoff.
//
// Levels, from the last good poll:
//
//	monitors_total, monitors_<status>       status is up, down, validating,
//	heartbeats_total, heartbeats_<status>   paused, pending or maintenance
//	incidents_open                          every unresolved incident
//	incidents_open_unacknowledged           ... Started
//	incidents_open_acknowledged             ... Acknowledged
//	incidents_open_validating               ... Validating
//
// Per-second rates, over each tick:
//
//	incidents_started, incidents_acknowledged, incidents_resolved,
//	incidents_reopened, webhooks_received
//
// Diagnostics:
//
//	stale_s        seconds since the last good poll
//	poll_failures  polls failed in a row
//
// With listen= the source also receives Better Stack's incident webhook,
// which isn't signed: each delivery must carry BETTERSTACK_WEBHOOK_SECRET
// in the X-Soundscape-Secret header or as the Basic auth password. Its
// events count through the same dedupe as polling, so an incident counts
// once whichever sees it first, and they move the open levels at once.
// webhooks_received is the rate of authenticated deliveries.
package betterstack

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

// Metrics names every metric the source emits, as the package doc
// describes them.
var Metrics = []string{
	"monitors_total", "monitors_up", "monitors_down", "monitors_validating",
	"monitors_paused", "monitors_pending", "monitors_maintenance",
	"heartbeats_total", "heartbeats_up", "heartbeats_down", "heartbeats_validating",
	"heartbeats_paused", "heartbeats_pending", "heartbeats_maintenance",
	"incidents_open", "incidents_open_unacknowledged", "incidents_open_acknowledged",
	"incidents_open_validating",
	"incidents_started", "incidents_acknowledged", "incidents_resolved", "incidents_reopened",
	"webhooks_received", "stale_s", "poll_failures",
}

// maxBackoff caps the wait after failed polls.
const maxBackoff = 5 * time.Minute

type Source struct {
	Client   *Client
	Interval time.Duration
	Verbose  bool
	// Listen, if set, is the address to receive incident webhooks on,
	// and Secret the secret each delivery must carry.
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

// Events sends each incident event, with when it happened, to f as well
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
		log.Printf("betterstack: polling %s every %s", s.Client, s.Interval)
	}

	var wg sync.WaitGroup
	defer wg.Wait()

	if s.Listen != "" {
		l, err := net.Listen("tcp", s.Listen)
		if err != nil {
			return fmt.Errorf("betterstack: webhook listener: %w", err)
		}
		if s.Verbose {
			log.Printf("betterstack: receiving incident webhooks on %s", l.Addr())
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
		r, err := s.Client.poll(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			r.began = began
			st.apply(r, now())
			return nil
		}
		if setupError(err) {
			return fmt.Errorf("betterstack: %w", err)
		}
		wait := retryWait(err, interval, failures, jitter())
		log.Printf("betterstack: first poll failed (%d in a row): %v; retrying in %s", failures, err, wait.Round(time.Second))
		if !sleep(ctx, wait) {
			return ctx.Err()
		}
	}
}

// setupError says whether a failed poll means the source is set up
// wrong, such as a rejected token, a missing permission or team, or a
// bad url, rather than Better Stack having a bad moment.
func setupError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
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
		began := now()
		r, err := s.Client.poll(ctx)
		r.began = began
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			st.fail()
			wait = retryWait(err, interval, failures, jitter())
			log.Printf("betterstack: poll failed (%d in a row): %v; retrying in %s", failures, err, wait.Round(time.Second))
			continue
		}
		st.apply(r, now())
		if s.Verbose {
			log.Printf("betterstack: %d monitors, %d heartbeats, %d open incidents", int(r.levels["monitors_total"]), int(r.levels["heartbeats_total"]), len(r.open))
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
