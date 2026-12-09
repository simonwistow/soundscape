package theme

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/event"
)

var start = time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

// timedOutput records when each event is sent, by a virtual clock.
type timedOutput struct {
	mu    sync.Mutex
	clock *clock.Virtual
	at    []time.Duration // since start
	names []string
}

func (o *timedOutput) Send(e event.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.at = append(o.at, o.clock.Now().Sub(start))
	switch e := e.(type) {
	case event.Sample:
		o.names = append(o.names, e.Actor)
	case event.Note:
		o.names = append(o.names, e.Actor)
	}
	return nil
}

func (o *timedOutput) times() []time.Duration {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]time.Duration(nil), o.at...)
}

func bellTheme() Theme {
	return Theme{Name: "village", Sounds: []Sound{{
		Name:       "bell",
		Type:       "probabilistic",
		Input:      "tickets_new",
		Trigger:    "events",
		MinGap:     2,
		MaxQueued:  4,
		Rate:       &Rate{Min: 0, Max: 1},
		Velocity:   &Range{Min: 40, Max: 90},
		DurationMs: 100,
		Notes:      []int{72},
	}}}
}

// eventRun is an engine on a virtual clock, its events driving bell.
func eventRun(t *testing.T, th Theme) (*Engine, *clock.Virtual, *timedOutput) {
	t.Helper()
	clk := clock.NewVirtual(start)
	out := &timedOutput{clock: clk}
	e := NewEngineWithSeed(th, out, 1)
	e.UseClock(clk)
	e.SetEventInputs([]string{"tickets_new"})
	return e, clk, out
}

func secs(s ...float64) []time.Duration {
	out := make([]time.Duration, len(s))
	for i, v := range s {
		out[i] = time.Duration(v * float64(time.Second))
	}
	return out
}

func sameTimes(t *testing.T, got, want []time.Duration) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("played at %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("played at %v, want %v", got, want)
		}
	}
}

func TestOneEventPlaysOneSoundWhenDue(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	e.Trigger("tickets_new", start.Add(70*time.Second))

	clk.Advance(start.Add(69 * time.Second))
	if n := len(out.times()); n != 0 {
		t.Fatalf("%d sounds before the event was due, want none", n)
	}
	clk.Advance(start.Add(5 * time.Minute))
	sameTimes(t, out.times(), secs(70))
	if out.names[0] != "bell" {
		t.Errorf("played %q, want bell", out.names[0])
	}
}

func TestEventsKeepTheirSpacing(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	for _, s := range []float64{61, 64, 75, 76.5, 90} {
		e.Trigger("tickets_new", start.Add(time.Duration(s*float64(time.Second))))
	}
	clk.Advance(start.Add(5 * time.Minute))
	// 76.5 is only 1.5s after 75, so min_gap pushes it to 77.
	sameTimes(t, out.times(), secs(61, 64, 75, 77, 90))
}

func TestSameTimeEventsAreSpreadByTheGap(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	for range 3 {
		e.Trigger("tickets_new", start.Add(10*time.Second))
	}
	clk.Advance(start.Add(time.Minute))
	sameTimes(t, out.times(), secs(10, 12, 14))
}

func TestAQueueBeyondItsCapDropsEvents(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	for range 10 {
		e.Trigger("tickets_new", start.Add(10*time.Second))
	}
	clk.Advance(start.Add(time.Minute))
	// max_queued is 4: four wait their turn, and the rest are dropped.
	sameTimes(t, out.times(), secs(10, 12, 14, 16))

	// Once they've played, there's room again.
	e.Trigger("tickets_new", start.Add(70*time.Second))
	clk.Advance(start.Add(2 * time.Minute))
	if got := out.times(); len(got) != 5 || got[4] != 70*time.Second {
		t.Errorf("after the queue emptied, played at %v; want a fifth at 1m10s", got)
	}
}

func TestLateEventsPlayNowWithoutABurst(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	clk.Advance(start.Add(time.Minute))
	// Due 30s, 20s and 10s ago: a poll that came late.
	for _, ago := range []float64{30, 20, 10} {
		e.Trigger("tickets_new", start.Add(time.Minute-time.Duration(ago*float64(time.Second))))
	}
	clk.Advance(start.Add(2 * time.Minute))
	sameTimes(t, out.times(), secs(60, 62, 64))
}

func TestStaleEventsAreDropped(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	clk.Advance(start.Add(time.Hour))
	e.Trigger("tickets_new", start) // an hour ago: history, not news
	clk.Advance(start.Add(2 * time.Hour))
	if n := len(out.times()); n != 0 {
		t.Errorf("an hour-old event played %d sounds, want none", n)
	}
}

func TestEventDrivenSoundIgnoresItsRate(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	// The rate a poll's events make: they're heard as events instead.
	for i := range 60 {
		e.Process(start.Unix()+int64(i), map[string]float64{"tickets_new": 1})
	}
	clk.Advance(start.Add(2 * time.Minute))
	if n := len(out.times()); n != 0 {
		t.Errorf("the rate played %d sounds on an event-driven input, want none", n)
	}
}

func TestEventSoundFallsBackToItsRateWithoutEvents(t *testing.T) {
	e, clk, out := eventRun(t, bellTheme())
	e.SetEventInputs(nil) // as under simulate, or a recording
	for i := range 60 {
		e.Process(start.Unix()+int64(i), map[string]float64{"tickets_new": 1})
	}
	clk.Advance(start.Add(2 * time.Minute))
	// About one a second for a minute.
	if n := len(out.times()); n < 30 || n > 90 {
		t.Errorf("rate 1/s for a minute played %d sounds, want about 60", n)
	}
	// An event on an input the mapping doesn't drive by events still plays.
	before := len(out.times())
	e.Trigger("tickets_new", clk.Now().Add(time.Second))
	clk.Advance(clk.Now().Add(time.Minute))
	if len(out.times()) != before+1 {
		t.Errorf("an event played %d sounds, want 1", len(out.times())-before)
	}
}

func TestEventsOnlyReachEventSounds(t *testing.T) {
	th := bellTheme()
	rateBell := th.Sounds[0]
	rateBell.Name, rateBell.Trigger = "rate-bell", ""
	th.Sounds = append(th.Sounds, rateBell)
	e, clk, out := eventRun(t, th)
	e.Trigger("tickets_new", start.Add(time.Second))
	e.Trigger("other", start.Add(time.Second))
	clk.Advance(start.Add(time.Minute))
	if got := strings.Join(out.names, ","); got != "bell" {
		t.Errorf("played %q, want only bell", got)
	}
}

func TestEventsUseTheTopOfTheVelocityRange(t *testing.T) {
	clk := clock.NewVirtual(start)
	out := &recordingOutput{}
	e := NewEngineWithSeed(bellTheme(), out, 1)
	e.UseClock(clk)
	e.SetEventInputs([]string{"tickets_new"})
	e.Trigger("tickets_new", start)
	clk.Advance(start.Add(time.Second))
	if len(out.events) != 1 {
		t.Fatalf("got %d events, want 1", len(out.events))
	}
	if n, ok := out.events[0].(event.Note); !ok || n.Velocity != 90 {
		t.Errorf("event = %#v, want a note at velocity 90", out.events[0])
	}
}

func TestValidateEventSettings(t *testing.T) {
	th := bellTheme()
	th.Sounds = append(th.Sounds,
		Sound{Name: "odd", Type: "probabilistic", Input: "x", Trigger: "sometimes", Rate: &Rate{Max: 1}, Notes: []int{60}},
		Sound{Name: "neg", Type: "probabilistic", Input: "x", Trigger: "events", MinGap: -1, MaxQueued: -2, Rate: &Rate{Max: 1}, Notes: []int{60}},
		Sound{Name: "loop", Type: "continuous", Input: "x", Trigger: "events", MinGap: 1, Controller: 1},
	)
	errs := Validate(th)
	for _, want := range []string{
		`unknown trigger "sometimes"`,
		"min_gap",
		"max_queued",
		"trigger only applies to probabilistic sounds",
		"min_gap only applies to probabilistic sounds",
	} {
		if !containsMsg(errs, want) {
			t.Errorf("Validate didn't say %q; got %v", want, errs)
		}
	}
}
