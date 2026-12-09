// Package github is a metrics source fed by GitHub Actions: how many
// workflow runs are queued and running in a set of repos, how often runs
// succeed and fail, and whether the latest builds on each repo's watched
// branch are red. The watched branch is branch=, or each repo's default
// branch.
//
// It polls every interval (30s by default), making two calls per repo
// one after another: the newest 50 runs, and the watched branch's newest
// 50 completed runs. Each call is conditional on the ETag of the last,
// and GitHub doesn't count a 304 against the rate limit. A setup mistake
// at launch, such as a repo the token can't see, ends the run; any other
// failure is retried with backoff, honouring retry-after and the rate
// limit's reset.
//
// Levels, from the last good poll:
//
//	runs_queued       runs queued, requested, waiting or pending, on any
//	                  branch, among each repo's newest 50
//	runs_in_progress  runs in progress, the same way
//	branches_red      watched branches where a workflow's latest run that
//	                  passed or failed failed, timed out or didn't start
//	red_for_s         how long the branch red longest has been red, from
//	                  its oldest failure in a row among the newest 50;
//	                  0 while none is red
//
// Per-second rates, over each tick:
//
//	runs_succeeded     runs that finished with success, on any branch
//	runs_failed        runs that finished with failure, timed_out or
//	                   startup_failure; cancelled and skipped runs count
//	                   as neither
//	jobs_started       jobs that started (webhooks only)
//	jobs_failed        jobs that failed (webhooks only)
//	webhooks_received  signed webhook deliveries
//
// Diagnostics:
//
//	stale_s        seconds since the last good poll
//	poll_failures  polls failed in a row
//
// Polling counts a run as it finishes between polls, so the first poll
// only seeds: runs already finished at launch aren't counted.
//
// With listen= the source also receives GitHub's workflow_run,
// workflow_job and check_suite webhooks, signed with
// GITHUB_WEBHOOK_SECRET. Only watched repos count. A run counts once,
// whichever of webhook and poll sees it first, and a webhook moves the
// levels at once. check_suite counts other CI apps' builds as runs; it
// leaves out GitHub Actions' own suites, whose runs already count.
package github

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

// Metrics names every metric the source emits, as the package doc
// describes them.
var Metrics = []string{
	"runs_queued", "runs_in_progress", "branches_red", "red_for_s",
	"runs_succeeded", "runs_failed", "jobs_started", "jobs_failed",
	"webhooks_received", "stale_s", "poll_failures",
}

// maxBackoff caps the wait after failed polls.
const maxBackoff = 5 * time.Minute

type Source struct {
	Client   *Client
	Repos    []Repo
	Interval time.Duration
	Verbose  bool
	// Listen, if set, is the address to receive webhooks on, and Secret
	// the secret their signatures are made with.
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

// Events sends each run and job event, with when it happened, to f as
// well as counting it in the rates.
func (s *Source) Events(f source.EmitEvent) { s.events = f }

func (s *Source) String() string {
	names := make([]string, len(s.Repos))
	for i, r := range s.Repos {
		names[i] = r.FullName()
	}
	return fmt.Sprintf("%s (%s)", s.Client, strings.Join(names, ", "))
}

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
	repos, err := s.startup(ctx, st, now)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if s.Verbose {
		for _, r := range repos {
			log.Printf("github: watching %s on %s", r.FullName(), r.Branch)
		}
		log.Printf("github: polling every %s", s.Interval)
	}

	var wg sync.WaitGroup
	defer wg.Wait()

	if s.Listen != "" {
		l, err := net.Listen("tcp", s.Listen)
		if err != nil {
			return fmt.Errorf("github: webhook listener: %w", err)
		}
		if s.Verbose {
			log.Printf("github: receiving webhooks on %s", l.Addr())
		}
		if s.listening != nil {
			s.listening(l.Addr())
		}
		hooks := newWebhooks(s.Secret, st, now, s.Verbose)
		wg.Go(func() { serve(ctx, l, hooks) })
	}

	wg.Go(func() { s.pollLoop(ctx, st, repos, now) })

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

// startup reads the default branch of each repo without branch=, then
// polls until a poll succeeds, and seeds st with it, so the source
// never starts by sounding quiet. A setup mistake ends the run; anything
// else is retried with the same backoff as later polls. It returns the
// repos with their branches.
func (s *Source) startup(ctx context.Context, st *state, now func() time.Time) ([]Repo, error) {
	sleep, jitter := s.timing()
	interval := max(s.Interval, minInterval)
	repos := append([]Repo(nil), s.Repos...)
	for failures := 1; ; failures++ {
		err := s.branches(ctx, repos)
		if err == nil {
			began := now()
			var r pollResult
			r, err = s.Client.poll(ctx, repos)
			if err == nil {
				r.began = began
				st.watch(repos)
				st.apply(r, now())
				return repos, nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if setupError(err) {
			return nil, fmt.Errorf("github: %w", err)
		}
		wait := nextWait(err, interval, failures, jitter(), s.Client.pause())
		log.Printf("github: first poll failed (%d in a row): %v; retrying in %s", failures, err, wait.Round(time.Second))
		if !sleep(ctx, wait) {
			return nil, ctx.Err()
		}
	}
}

// branches fills in each repo's default branch where it has none.
func (s *Source) branches(ctx context.Context, repos []Repo) error {
	for i, r := range repos {
		if r.Branch != "" {
			continue
		}
		b, err := s.Client.defaultBranch(ctx, r)
		if err != nil {
			return &callError{r.FullName(), "/repos/" + r.FullName(), err}
		}
		repos[i].Branch = b
	}
	return nil
}

// setupError says whether a failed call means the source is set up
// wrong, such as a rejected token, a repo it can't see or a bad url,
// rather than GitHub having a bad moment or rationing requests.
func setupError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.RateLimited {
		return false
	}
	switch apiErr.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// nextWait is the wait before the next poll: the interval after a good
// poll, or backoff after failures failed polls in a row ending with
// err. Either way it lasts until the rate limit resets, if pause says
// none is left.
func nextWait(err error, interval time.Duration, failures int, jitter float64, pause time.Duration) time.Duration {
	if err == nil {
		return max(interval, pause)
	}
	var retryAfter time.Duration
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		retryAfter = apiErr.RetryAfter
	}
	return max(backoff(interval, failures, retryAfter, jitter), pause)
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
func (s *Source) pollLoop(ctx context.Context, st *state, repos []Repo, now func() time.Time) {
	sleep, jitter := s.timing()
	interval := max(s.Interval, minInterval)

	wait, failures := nextWait(nil, interval, 0, 0, s.Client.pause()), 0
	for sleep(ctx, wait) {
		began := now()
		r, err := s.Client.poll(ctx, repos)
		r.began = began
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			st.fail()
			wait = nextWait(err, interval, failures, jitter(), s.Client.pause())
			log.Printf("github: poll failed (%d in a row): %v; retrying in %s", failures, err, wait.Round(time.Second))
			continue
		}
		st.apply(r, now())
		if s.Verbose {
			log.Printf("github: %d runs queued or in progress", len(r.active))
		}
		failures = 0
		wait = nextWait(nil, interval, 0, 0, s.Client.pause())
	}
}

// backoff is the wait after failures polls in a row: interval·2^failures
// with ±20% jitter, at most maxBackoff, and never less than retryAfter.
// jitter is in [0,1); 0.5 is none.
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
