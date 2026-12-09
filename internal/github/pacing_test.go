package github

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

func finishedRun(id int64, conclusion string, at time.Time) run {
	return run{ID: id, RunAttempt: 1, Status: "completed", Conclusion: conclusion, UpdatedAt: at}
}

func pacedState() *state {
	st := newState()
	st.pollDelay, st.hookDelay = pollDelay, source.WebhookDelay
	st.apply(pollResult{active: map[int64]string{}, workflows: map[string]workflow{}}, t0)
	return st
}

func TestPolledRunsCarryWhenTheyFinished(t *testing.T) {
	st := pacedState()
	passedAt, failedAt := t0.Add(5*time.Second), t0.Add(22*time.Second)
	st.apply(pollResult{
		active:    map[int64]string{},
		workflows: map[string]workflow{},
		completed: []run{finishedRun(2, "failure", failedAt), finishedRun(1, "success", passedAt)},
	}, t0.Add(30*time.Second))
	sameEvents(t, st.takeEvents(), []source.Event{
		{Metric: "runs_succeeded", At: passedAt, Delay: pollDelay},
		{Metric: "runs_failed", At: failedAt, Delay: pollDelay},
	})
}

func TestRunsFinishedBeforeLaunchAreNotEvents(t *testing.T) {
	st := newState()
	st.apply(pollResult{
		active: map[int64]string{}, workflows: map[string]workflow{},
		completed: []run{finishedRun(1, "success", ago(time.Hour))},
	}, t0)
	if got := st.takeEvents(); len(got) != 0 {
		t.Errorf("the seeding poll reported %v, want nothing", got)
	}
}

func TestWebhookRunsAndJobsPlaySoonAfterTheyArrive(t *testing.T) {
	st := pacedState()
	st.watch([]Repo{{Owner: "acme", Name: "api", Branch: "main"}})
	at := t0.Add(time.Minute)
	st.workflowRun("completed", "acme/api", finishedRun(3, "failure", ago(time.Second)), at)
	st.job("in_progress", 7, 1, "", at)
	sameEvents(t, st.takeEvents(), []source.Event{
		{Metric: "runs_failed", At: at, Delay: source.WebhookDelay},
		{Metric: "jobs_started", At: at, Delay: source.WebhookDelay},
	})
	// The poll that finds the same run doesn't report it again.
	st.apply(pollResult{
		active: map[int64]string{}, workflows: map[string]workflow{},
		completed: []run{finishedRun(3, "failure", ago(time.Second))},
	}, at.Add(time.Second))
	if got := st.takeEvents(); len(got) != 0 {
		t.Errorf("the poll reported %v again", got)
	}
}
