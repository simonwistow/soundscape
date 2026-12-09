package source

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

func TestPendingTakesEventsInPlayingOrder(t *testing.T) {
	var p Pending
	p.Add("b", t0.Add(3*time.Second), time.Minute)
	p.Add("a", t0.Add(time.Second), time.Minute)
	p.Add("c", t0.Add(2*time.Second), 5*time.Second) // plays first: due at t0+7s
	got := p.Take()
	want := []Event{
		{Metric: "c", At: t0.Add(2 * time.Second), Delay: 5 * time.Second},
		{Metric: "a", At: t0.Add(time.Second), Delay: time.Minute},
		{Metric: "b", At: t0.Add(3 * time.Second), Delay: time.Minute},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Take() = %v, want %v", got, want)
	}
	if again := p.Take(); len(again) != 0 {
		t.Errorf("a second Take() = %v, want nothing", again)
	}
}

func TestSpreadPlacesEventsEvenlyAcrossTheWindow(t *testing.T) {
	got := Spread(4, t0, t0.Add(time.Minute))
	want := []time.Time{
		t0.Add(7500 * time.Millisecond),
		t0.Add(22500 * time.Millisecond),
		t0.Add(37500 * time.Millisecond),
		t0.Add(52500 * time.Millisecond),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Spread(4, 1m) = %v, want %v", got, want)
	}
	if got := Spread(0, t0, t0.Add(time.Minute)); len(got) != 0 {
		t.Errorf("Spread(0) = %v, want none", got)
	}
	// No window, as before a first poll: all at its end.
	if got := Spread(2, t0, t0); !reflect.DeepEqual(got, []time.Time{t0, t0}) {
		t.Errorf("Spread over no window = %v, want both at its end", got)
	}
}

// eventful ticks once and reports two events.
type eventful struct {
	events EmitEvent
}

func (e *eventful) Events(f EmitEvent) { e.events = f }

func (e *eventful) Run(ctx context.Context, emit Emit) error {
	e.events(Event{Metric: "issues_created", At: t0, Delay: time.Minute})
	e.events(Event{Metric: "issues_commented", At: t0.Add(time.Second), Delay: time.Minute})
	emit(1, map[string]float64{"issues_created": 1})
	<-ctx.Done()
	return nil
}

func TestMergedForwardsEventsWithTheirSourcesName(t *testing.T) {
	m := Merge([]Part{{Name: "jira", Source: &eventful{}}, {Name: "plain", Source: &ticker{}}})
	var mu sync.Mutex
	var got []Event
	m.Events(func(ev Event) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, ev)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_ = m.Run(ctx, func(int64, map[string]float64) {})

	mu.Lock()
	defer mu.Unlock()
	want := []Event{
		{Metric: "jira.issues_created", At: t0, Delay: time.Minute},
		{Metric: "jira.issues_commented", At: t0.Add(time.Second), Delay: time.Minute},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func TestMergedWithoutAnEventSinkDropsEvents(t *testing.T) {
	m := Merge([]Part{{Name: "jira", Source: &eventful{}}})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// eventful calls its sink unconditionally: Merged must give it one.
	_ = m.Run(ctx, func(int64, map[string]float64) {})
}

// ticker ticks every 10ms with no events.
type ticker struct{}

func (ticker) Run(ctx context.Context, emit Emit) error {
	tk := time.NewTicker(10 * time.Millisecond)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tk.C:
			emit(1, map[string]float64{"x": 1})
		}
	}
}
