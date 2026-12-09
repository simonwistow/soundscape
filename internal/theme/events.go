package theme

import (
	"log"
	"time"
)

// A probabilistic sound with trigger: events plays once for each event a
// source reports on its input, when the event is due: when it happened,
// plus the source's delay (see source.Event). Events keep their real
// spacing, a little behind reality, rather than all sounding in the
// second a poll found them. Its rate only plays when no events drive its
// input, as under the simulation or a recording, so the same theme still
// works there.
//
// min_gap (seconds, default 1) is the least time between two of its
// sounds: one due sooner waits its turn. max_queued (default 8) is how
// many may be waiting their turn at once; more are dropped, and logged.
// Events far enough apart never wait, so a busy minute plays in full;
// only a burst is thinned.
const (
	defaultMinGap    = 1.0
	defaultMaxQueued = 8
	// staleEvent is how late an event may be and still play. One found
	// later than this, such as on a poll after a long outage, is history
	// rather than news.
	staleEvent = 2 * time.Minute
	// dropLogEvery bounds how often a sound's dropped events are logged.
	dropLogEvery = time.Minute
)

// pacer is one event-driven sound's queue.
type pacer struct {
	// next is the earliest its next sound may play.
	next time.Time
	// dropped counts drops since the last log, at loggedAt.
	dropped  int
	loggedAt time.Time
}

// SetEventInputs names the inputs events drive. Event-driven sounds on
// them play only for events; on any other input they play from their
// rate instead.
func (e *Engine) SetEventInputs(inputs []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.eventInputs = make(map[string]bool, len(inputs))
	for _, name := range inputs {
		e.eventInputs[name] = true
	}
}

// eventDriven says whether a sound plays for events instead of from its
// rate. The caller holds mu.
func (e *Engine) eventDriven(sound Sound) bool {
	return sound.Trigger == "events" && e.eventInputs[sound.Input]
}

// Trigger plays, at due, each event-driven sound on input once.
func (e *Engine) Trigger(input string, due time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	for _, sound := range e.theme.Sounds {
		if sound.Type != "probabilistic" || sound.Trigger != "events" || sound.Input != input {
			continue
		}
		e.schedule(sound, due, now)
	}
}

// schedule queues one of sound's sounds for due, or as soon after as its
// gap allows. The caller holds mu.
func (e *Engine) schedule(sound Sound, due, now time.Time) {
	if e.pacers == nil {
		e.pacers = make(map[string]*pacer)
	}
	p := e.pacers[sound.Name]
	if p == nil {
		p = &pacer{}
		e.pacers[sound.Name] = p
	}

	at := due
	if late := now.Sub(at); late > 0 {
		if late > staleEvent {
			e.drop(sound, p, now)
			return
		}
		at = now
	}
	gap := sound.MinGap
	if gap == 0 {
		gap = defaultMinGap
	}
	step := time.Duration(gap * float64(time.Second))
	limit := sound.MaxQueued
	if limit == 0 {
		limit = defaultMaxQueued
	}
	if at.Before(p.next) {
		// It waits its turn behind the others the gap has pushed back:
		// the wait says how many there are.
		if p.next.Sub(at) >= time.Duration(limit)*step {
			e.drop(sound, p, now)
			return
		}
		at = p.next
	}
	p.next = at.Add(step)

	ev, ok := e.call(sound, 1)
	if !ok {
		return
	}
	e.after(at.Sub(now), func() { _ = e.output.Send(ev) })
}

// drop notes an event too late or too many to play, logging at most once
// a minute for each sound. The caller holds mu.
func (e *Engine) drop(sound Sound, p *pacer, now time.Time) {
	p.dropped++
	if !p.loggedAt.IsZero() && now.Sub(p.loggedAt) < dropLogEvery {
		return
	}
	log.Printf("theme: %s: dropped %d event(s), too late or too many at once", sound.Name, p.dropped)
	p.dropped = 0
	p.loggedAt = now
}
