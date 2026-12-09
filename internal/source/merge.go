package source

import (
	"context"
	"fmt"
	"maps"
	"time"
)

// Part is one of several sources run together, and the name that
// prefixes its metrics.
type Part struct {
	Name   string
	Source Source
}

// Merged runs several sources as one, each metric prefixed with its
// source's name and a dot (sentry.errors). Sources tick at their own pace,
// so it emits a tick once every source that has ticked has ticked again,
// or Wait after a round's first tick, whichever comes first. A source that
// ticked more than once in a round gives the mean of each metric, a
// metric missing from one of its ticks counting as 0 there, as a rate
// left out when it's zero should. One that didn't tick in time repeats its
// last values, and one that hasn't ticked yet is left out.
//
// It can't be stepped, so several sources always run in real time.
type Merged struct {
	Parts []Part
	// Wait is the longest a round waits for a slow source.
	Wait time.Duration
	// Now times the merged ticks.
	Now func() time.Time

	events EmitEvent
}

// Events passes on the events of every part that reports them, each
// metric prefixed as its rates are.
func (m *Merged) Events(f EmitEvent) { m.events = f }

// Merge runs parts as one source.
func Merge(parts []Part) *Merged {
	return &Merged{Parts: parts, Wait: 2 * time.Second, Now: time.Now}
}

type partTick struct {
	part    int
	metrics map[string]float64
}

type partDone struct {
	part int
	err  error
}

// partState is what one part has contributed.
type partState struct {
	started bool
	// sums and ticks are this round's.
	sums  map[string]float64
	ticks int
	// last is what it contributed to the previous merged tick.
	last map[string]float64
}

// Run runs every part until ctx ends, one fails, or one ends (a recording
// that's played out), and then stops the rest.
func (m *Merged) Run(ctx context.Context, emit Emit) error {
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ticks := make(chan partTick)
	done := make(chan partDone, len(m.Parts))
	for i, p := range m.Parts {
		if es, ok := p.Source.(EventSource); ok {
			es.Events(func(ev Event) {
				if m.events == nil {
					return
				}
				ev.Metric = p.Name + "." + ev.Metric
				m.events(ev)
			})
		}
		go func() {
			err := p.Source.Run(ctx, func(_ int64, metrics map[string]float64) {
				select {
				case ticks <- partTick{i, maps.Clone(metrics)}:
				case <-ctx.Done():
				}
			})
			done <- partDone{i, err}
		}()
	}
	running := len(m.Parts)
	// stop stops every part and waits for them.
	stop := func() {
		cancel()
		for ; running > 0; running-- {
			<-done
		}
	}

	states := make([]partState, len(m.Parts))
	var last int64
	var deadline <-chan time.Time
	flush := func() {
		out := map[string]float64{}
		for i, p := range m.Parts {
			s := &states[i]
			if s.ticks > 0 {
				s.last = make(map[string]float64, len(s.sums))
				for k, v := range s.sums {
					s.last[k] = v / float64(s.ticks)
				}
				s.sums, s.ticks = nil, 0
			}
			for k, v := range s.last {
				out[p.Name+"."+k] = v
			}
		}
		last = max(last+1, m.Now().Unix())
		deadline = nil
		emit(last, out)
	}

	for {
		select {
		case t := <-ticks:
			s := &states[t.part]
			s.started = true
			if s.sums == nil {
				s.sums = map[string]float64{}
			}
			for k, v := range t.metrics {
				s.sums[k] += v
			}
			s.ticks++
			if deadline == nil {
				deadline = time.After(m.Wait)
			}
			if allTicked(states) {
				flush()
			}
		case <-deadline:
			flush()
		case d := <-done:
			running--
			stop()
			if parent.Err() != nil {
				return parent.Err()
			}
			if d.err != nil {
				return fmt.Errorf("%s: %w", m.Parts[d.part].Name, d.err)
			}
			return nil
		case <-parent.Done():
			stop()
			return parent.Err()
		}
	}
}

// allTicked says whether every part that has ever ticked has ticked this
// round.
func allTicked(states []partState) bool {
	for _, s := range states {
		if s.started && s.ticks == 0 {
			return false
		}
	}
	return true
}
