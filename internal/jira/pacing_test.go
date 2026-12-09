package jira

import (
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/theme"
)

const pollDelay = 70 * time.Second

// sameEvents compares events, their times by instant.
func sameEvents(t *testing.T, got, want []source.Event) {
	t.Helper()
	ok := len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		ok = got[i].Metric == want[i].Metric && got[i].At.Equal(want[i].At) && got[i].Delay == want[i].Delay
	}
	if !ok {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func pacedState() *state {
	st := seeded()
	st.pollDelay, st.hookDelay = pollDelay, source.WebhookDelay
	return st
}

func TestPolledEventsCarryTheirOwnTimes(t *testing.T) {
	st := pacedState()
	created, moved, commented := t0.Add(5*time.Second), t0.Add(20*time.Second), t0.Add(41*time.Second)
	st.apply(withIssues(t, fixture{
		id: "1", created: created,
		histories: []string{statusChange("h1", moved)},
		comments:  []string{commentAt("c1", commented)},
	}), t0.Add(time.Minute))

	sameEvents(t, st.takeEvents(), []source.Event{
		{Metric: "issues_created", At: created, Delay: pollDelay},
		{Metric: "issues_transitioned", At: moved, Delay: pollDelay},
		{Metric: "issues_commented", At: commented, Delay: pollDelay},
	})
	if again := st.takeEvents(); len(again) != 0 {
		t.Errorf("events taken twice: %v", again)
	}
}

func TestEventsCountOnceLikeTheirRates(t *testing.T) {
	st := pacedState()
	r := withIssues(t, fixture{id: "1", created: t0.Add(5 * time.Second)})
	st.apply(r, t0.Add(time.Minute))
	st.apply(r, t0.Add(2*time.Minute)) // the next poll finds it again
	if got := st.takeEvents(); len(got) != 1 {
		t.Errorf("events = %v, want the creation once", got)
	}
}

func TestNewBreachesAreSpreadSinceTheLastPoll(t *testing.T) {
	st := pacedState()
	st.apply(levels(0, "OPS-1", "OPS-2"), t0.Add(time.Minute))
	sameEvents(t, st.takeEvents(), []source.Event{
		{Metric: "sla_breached", At: t0.Add(15 * time.Second), Delay: pollDelay},
		{Metric: "sla_breached", At: t0.Add(45 * time.Second), Delay: pollDelay},
	})
}

func TestWebhookEventsPlaySoonAfterTheyArrive(t *testing.T) {
	st := pacedState()
	at := t0.Add(90 * time.Second)
	st.event("comment/9", at, "issues_commented")
	sameEvents(t, st.takeEvents(), []source.Event{{Metric: "issues_commented", At: at, Delay: source.WebhookDelay}})
}

func TestWebhooksReceivedIsNotAnEvent(t *testing.T) {
	st := pacedState()
	st.received("d1", t0)
	if got := st.takeEvents(); len(got) != 0 {
		t.Errorf("events = %v, want none", got)
	}
}

// bellOutput records when each bell rings, by the virtual clock.
type bellOutput struct {
	mu    sync.Mutex
	clock *clock.Virtual
	rang  []time.Time
}

func (o *bellOutput) Send(e event.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if n, ok := e.(event.Note); ok && n.Actor == "hand-bell" {
		o.rang = append(o.rang, o.clock.Now())
	}
	return nil
}

// A poll that finds five tickets created at known times rings five
// bells, each a poll interval and the margin after its ticket.
func TestFiveTicketsRingFiveBellsWhenTheyWereCreated(t *testing.T) {
	f, c := newFake(t)
	src := testSource(c)
	var now atomic.Int64
	now.Store(t0.UnixNano())
	src.now = func() time.Time { return time.Unix(0, now.Load()).UTC() }

	created := []time.Duration{5 * time.Second, 12 * time.Second, 30 * time.Second, 31 * time.Second, 50 * time.Second}
	polls := 0
	src.sleep = fastSleep(func(time.Duration) {
		polls++
		if polls == 1 {
			f.set(func(f *fakeAPI) {
				for i, d := range created {
					f.issues = append(f.issues, fixture{id: fmt.Sprint(i + 1), created: t0.Add(d)}.json())
				}
			})
			now.Store(t0.Add(time.Minute).UnixNano())
		}
	})

	var mu sync.Mutex
	var events []source.Event
	src.Events(func(ev source.Event) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	})
	collect(t, src, func([]map[string]float64) bool {
		mu.Lock()
		defer mu.Unlock()
		return len(events) >= len(created)
	})

	// Through the mapping and the engine, as a run does.
	m := mapping.Mapping{Inputs: map[string]mapping.Input{"tickets_new": {Metric: "issues_created"}}}
	conditioner := mapping.NewConditioner(m)
	clk := clock.NewVirtual(t0.Add(time.Minute))
	out := &bellOutput{clock: clk}
	engine := theme.NewEngineWithSeed(theme.Theme{Name: "village", Sounds: []theme.Sound{{
		Name: "hand-bell", Type: "probabilistic", Input: "tickets_new", Trigger: "events",
		Rate: &theme.Rate{Max: 1}, Notes: []int{84},
	}}}, out, 1)
	engine.UseClock(clk)
	engine.SetEventInputs(mapping.EventInputs(m, []string{"issues_created"}))
	mu.Lock()
	for _, ev := range events {
		for _, input := range conditioner.Route(ev.Metric) {
			engine.Trigger(input, ev.Due())
		}
	}
	mu.Unlock()
	clk.Advance(t0.Add(5 * time.Minute))

	var want []time.Time
	for _, d := range created {
		want = append(want, t0.Add(d).Add(src.Interval+source.PollMargin))
	}
	if !reflect.DeepEqual(out.rang, want) {
		t.Errorf("bells rang at %v, want %v", out.rang, want)
	}
}
