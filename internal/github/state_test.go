package github

import (
	"testing"
	"time"
)

func done(id int64, attempt int, conclusion string) run {
	return run{ID: id, WorkflowID: 1, HeadBranch: "main", Status: "completed", Conclusion: conclusion, RunAttempt: attempt}
}

func result(active map[int64]string, completed ...run) pollResult {
	if active == nil {
		active = map[int64]string{}
	}
	return pollResult{active: active, completed: completed, workflows: map[string]workflow{}}
}

func checkRates(t *testing.T, st *state, when string, elapsed float64, succeeded, failed float64) {
	t.Helper()
	m := st.snapshot(t0, elapsed)
	if m["runs_succeeded"] != succeeded || m["runs_failed"] != failed {
		t.Errorf("%s: succeeded %v, failed %v; want %v and %v", when, m["runs_succeeded"], m["runs_failed"], succeeded, failed)
	}
}

func TestFirstPollCountsNothing(t *testing.T) {
	st := newState()
	st.apply(result(nil, done(1, 1, "success"), done(2, 1, "failure")), t0)
	checkRates(t, st, "first poll", 1, 0, 0)
}

// A run that finished between polls counts once, however many polls
// see it; a re-run counts again.
func TestCompletionsCountOnce(t *testing.T) {
	st := newState()
	st.apply(result(nil, done(1, 1, "success")), t0)
	st.apply(result(nil, done(2, 1, "success"), done(3, 1, "failure"), done(4, 1, "timed_out"), done(5, 1, "startup_failure"), done(6, 1, "cancelled"), done(1, 1, "success")), t0)
	checkRates(t, st, "second poll", 2, 0.5, 1.5)

	st.apply(result(nil, done(2, 1, "success"), done(3, 1, "failure"), done(1, 1, "success")), t0)
	checkRates(t, st, "the same runs again", 1, 0, 0)

	st.apply(result(nil, done(3, 2, "success"), done(2, 1, "success")), t0)
	checkRates(t, st, "a re-run", 1, 1, 0)
}

func TestRunSeenRunningThenDoneCountsOnce(t *testing.T) {
	st := newState()
	st.apply(result(map[int64]string{7: "in_progress"}), t0)
	if m := st.snapshot(t0, 1); m["runs_in_progress"] != 1 {
		t.Errorf("in progress = %v", m["runs_in_progress"])
	}
	st.apply(result(nil, done(7, 1, "failure")), t0)
	st.apply(result(nil, done(7, 1, "failure")), t0)
	m := st.snapshot(t0, 1)
	if m["runs_failed"] != 1 {
		t.Errorf("runs_failed = %v, want 1", m["runs_failed"])
	}
	if m["runs_in_progress"] != 0 {
		t.Errorf("in progress = %v, want 0", m["runs_in_progress"])
	}
}

// Keys are forgotten after a day, so the seen set doesn't grow forever.
func TestSeenIsPruned(t *testing.T) {
	st := newState()
	st.apply(result(nil, done(1, 1, "success")), t0)
	st.apply(result(nil), t0.Add(25*time.Hour))
	if len(st.seen) != 0 {
		t.Errorf("seen = %v after a day", st.seen)
	}
}

// A quiet repo's runs stay on the newest page for days, and mustn't
// count again once a day has passed.
func TestRunStillListedIsNotRecounted(t *testing.T) {
	st := newState()
	st.apply(result(nil), t0)
	st.apply(result(nil, done(1, 1, "failure")), t0)
	st.snapshot(t0, 1)
	for h := 1; h <= 30; h++ {
		st.apply(result(nil, done(1, 1, "failure")), t0.Add(time.Duration(h)*time.Hour))
	}
	checkRates(t, st, "30 hours later", 1, 0, 0)
}
