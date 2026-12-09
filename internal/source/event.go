package source

import (
	"slices"
	"time"
)

// Event is one discrete thing that happened, such as a ticket created or
// a build that failed. A source that reports events still counts them in
// its per-second rates; the event says when it really happened, so a
// theme can play it then, rather than when a poll found it.
type Event struct {
	// Metric is the rate the event counts towards, such as
	// issues_created.
	Metric string
	// At is when it happened, as near as the source can tell.
	At time.Time
	// Delay is how far behind At to play it: about a poll interval and a
	// margin for an event found by polling, or a few seconds for one
	// pushed by a webhook. Played at At+Delay, events keep their real
	// spacing.
	Delay time.Duration
}

// The delays sources give their events, so every source keeps the same
// rhythm. A polled event is played PollMargin more than a poll interval
// after it happened, by when the poll that finds it has usually come
// back; a webhook's is played WebhookDelay after it arrived.
const (
	PollMargin   = 10 * time.Second
	WebhookDelay = 5 * time.Second
)

// Due is when the event should be heard.
func (e Event) Due() time.Time { return e.At.Add(e.Delay) }

// EmitEvent receives an event. It may be called from any goroutine.
type EmitEvent func(Event)

// EventSource is a Source that also reports discrete events, each once.
// Events is called before Run, and only once.
type EventSource interface {
	Source
	Events(EmitEvent)
}

// Pending collects a source's events between ticks. It isn't safe for
// concurrent use: the source's own lock guards it.
type Pending struct {
	events []Event
}

// Add notes an event.
func (p *Pending) Add(metric string, at time.Time, delay time.Duration) {
	p.events = append(p.events, Event{Metric: metric, At: at, Delay: delay})
}

// Take returns the events noted since the last Take, in the order they
// are due, and forgets them.
func (p *Pending) Take() []Event {
	out := p.events
	p.events = nil
	slices.SortStableFunc(out, func(a, b Event) int { return a.Due().Compare(b.Due()) })
	return out
}

// Spread gives n events with no times of their own, such as the
// differences between two polls, times spaced evenly across from..to:
// each in the middle of its share. With no window, they all fall at to.
func Spread(n int, from, to time.Time) []time.Time {
	out := make([]time.Time, n)
	window := to.Sub(from)
	for i := range out {
		if window <= 0 {
			out[i] = to
			continue
		}
		out[i] = from.Add(time.Duration((float64(i) + 0.5) * float64(window) / float64(n)))
	}
	return out
}
