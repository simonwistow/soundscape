package betterstack

import (
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

const pollDelay = 40 * time.Second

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
	st := newState()
	st.pollDelay, st.hookDelay = pollDelay, source.WebhookDelay
	st.apply(result(nil, nil), t0)
	return st
}

func TestPolledIncidentsCarryTheirOwnTimes(t *testing.T) {
	st := pacedState()
	started, acked := t0.Add(4*time.Second), t0.Add(9*time.Second)
	open := incident{id: "1", status: "Acknowledged", startedAt: started, acknowledgedAt: acked}
	quick := incident{id: "2", status: "Resolved", startedAt: t0.Add(11 * time.Second), resolvedAt: t0.Add(20 * time.Second)}
	st.apply(result([]incident{open}, []incident{quick}), t0.Add(30*time.Second))
	sameEvents(t, st.takeEvents(), []source.Event{
		{Metric: "incidents_started", At: started, Delay: pollDelay},
		{Metric: "incidents_acknowledged", At: acked, Delay: pollDelay},
		{Metric: "incidents_started", At: t0.Add(11 * time.Second), Delay: pollDelay},
		{Metric: "incidents_resolved", At: t0.Add(20 * time.Second), Delay: pollDelay},
	})
}

func TestPolledEventsWithoutATimeFallInTheMiddleOfThePoll(t *testing.T) {
	st := pacedState()
	st.apply(result([]incident{inc("1", "Started")}, nil), t0.Add(30*time.Second))
	sameEvents(t, st.takeEvents(), []source.Event{
		{Metric: "incidents_started", At: t0.Add(15 * time.Second), Delay: pollDelay},
	})
}

func TestSeedingReportsNoEvents(t *testing.T) {
	st := newState()
	st.apply(result([]incident{inc("1", "Started")}, []incident{resolvedAt("2", t0)}), t0)
	if got := st.takeEvents(); len(got) != 0 {
		t.Errorf("the seeding poll reported %v, want nothing", got)
	}
}

func TestWebhookIncidentsPlaySoonAfterTheyArrive(t *testing.T) {
	st := pacedState()
	at := t0.Add(time.Minute)
	st.webhook("started", "5", at)
	st.webhook("resolved", "5", at.Add(time.Second))
	sameEvents(t, st.takeEvents(), []source.Event{
		{Metric: "incidents_started", At: at, Delay: source.WebhookDelay},
		{Metric: "incidents_resolved", At: at.Add(time.Second), Delay: source.WebhookDelay},
	})
}
