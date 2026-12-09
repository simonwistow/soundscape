package source

import (
	"context"
	"log"
	"sync"
	"time"
)

// FreshMetric is the metric a watched source adds to every tick: 1 while
// its data is current, 0 once it's stale. A mapping can combine several
// sources' with combine: mean, for the share of them that are fresh.
const FreshMetric = "fresh"

// StalePolls is how many poll intervals a source may go without a good
// poll before its data counts as stale, unless stale_after= says
// otherwise.
const StalePolls = 3

// Polled is a source whose data can go stale: one that polls an API. Only
// a good poll keeps it fresh. Webhooks don't, because the levels it holds
// (monitors down, incidents open, branches red) come from polls, and
// they're what would be out of date.
type Polled interface {
	Source
	// PollInterval is how often it polls while all is well.
	PollInterval() time.Duration
	// PollAge reads, from one of its ticks, how long it is since its last
	// good poll. ok is false if the tick doesn't say.
	PollAge(metrics map[string]float64) (age time.Duration, ok bool)
}

// Watch returns src, if it polls, with FreshMetric on every tick. It
// counts as stale once its last good poll is more than staleAfter ago (0
// means StalePolls of its intervals). While it's stale its events are
// dropped, and so are its eventMetrics' rates, so nothing it last heard
// plays on as though it were news; its levels are held at their last
// values. It logs when the source goes stale and when it comes back.
//
// A source that doesn't poll, such as the simulation or a recording, is
// returned as it is: it never goes stale.
func Watch(name string, src Source, staleAfter time.Duration, eventMetrics []string) Source {
	p, ok := src.(Polled)
	if !ok {
		return src
	}
	if staleAfter <= 0 {
		staleAfter = StalePolls * p.PollInterval()
	}
	if staleAfter <= 0 {
		// It can't say how often it polls, so there's no telling when
		// it's late.
		return src
	}
	return &watched{name: name, src: p, staleAfter: staleAfter, eventMetrics: eventMetrics}
}

type watched struct {
	name         string
	src          Polled
	staleAfter   time.Duration
	eventMetrics []string

	mu    sync.Mutex
	stale bool
}

// Events passes on the source's events, apart from those that come while
// it's stale.
func (w *watched) Events(f EmitEvent) {
	es, ok := w.src.(EventSource)
	if !ok {
		return
	}
	es.Events(func(ev Event) {
		w.mu.Lock()
		stale := w.stale
		w.mu.Unlock()
		if !stale {
			f(ev)
		}
	})
}

func (w *watched) Run(ctx context.Context, emit Emit) error {
	return w.src.Run(ctx, func(ts int64, m map[string]float64) {
		age, ok := w.src.PollAge(m)
		stale := ok && age > w.staleAfter

		w.mu.Lock()
		was := w.stale
		w.stale = stale
		w.mu.Unlock()
		switch {
		case stale && !was:
			log.Printf("freshness: %s is stale: no good poll for %s (stale after %s)", w.name, age.Round(time.Second), w.staleAfter)
		case !stale && was:
			log.Printf("freshness: %s is back", w.name)
		}

		out := make(map[string]float64, len(m)+1)
		for k, v := range m {
			out[k] = v
		}
		out[FreshMetric] = 1
		if stale {
			out[FreshMetric] = 0
			for _, k := range w.eventMetrics {
				if _, ok := out[k]; ok {
					out[k] = 0
				}
			}
		}
		emit(ts, out)
	})
}
