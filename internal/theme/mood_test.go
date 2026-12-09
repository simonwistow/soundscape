package theme

import (
	"math"
	"slices"
	"testing"

	"github.com/simonwistow/soundscape/internal/event"
)

// testMood waits 15 seconds before turning to threat, 60 before leaving
// it, and 180 before settling back to calm, and fades over 8.
func testMood() Mood {
	return Mood{Threat: "threat", Recovering: "recovering", Threshold: 0.5, Confirm: 15, Hold: 60, Settle: 180, Crossfade: 8}
}

// moodTheme has a mood, and three cc gauges that report its values, so
// tests can watch them.
func moodTheme(m Mood) Theme {
	th := Theme{Name: "test", Mood: &m}
	for i, name := range MoodInputs {
		th.Sounds = append(th.Sounds, Sound{
			Name: "gauge-" + name, Type: "continuous", Input: name, Controller: i + 1, MinValue: 0, MaxValue: 1,
		})
	}
	return th
}

// moodRun plays a mood theme one second at a time.
type moodRun struct {
	engine *Engine
	out    *recordingOutput
	next   int64 // the next second to play
}

func newMoodRun(m Mood) *moodRun {
	out := &recordingOutput{}
	return &moodRun{engine: NewEngineWithSeed(moodTheme(m), out, 1), out: out}
}

// until plays every second from where the run has got to until second t,
// with threat and recovering at the values given, and returns the mood's
// values (calm, threat, recovering) after each second.
func (r *moodRun) until(t int64, threat, recovering float64) [][3]float64 {
	var all [][3]float64
	for ; r.next <= t; r.next++ {
		r.engine.Process(1000+r.next, map[string]float64{"threat": threat, "recovering": recovering})
		all = append(all, r.values())
	}
	return all
}

func (r *moodRun) values() [3]float64 {
	var v [3]float64
	for i, ev := range r.out.events[len(r.out.events)-3:] {
		v[i] = ev.(event.Control).Value
	}
	return v
}

// state names the mood the run is in.
func (r *moodRun) state() string {
	if r.engine.mood == nil {
		return "none"
	}
	return MoodInputs[r.engine.mood.current]
}

func (r *moodRun) wantState(t *testing.T, want string) {
	t.Helper()
	if got := r.state(); got != want {
		t.Fatalf("the mood is %s, want %s", got, want)
	}
}

func near(a, b [3]float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-9 {
			return false
		}
	}
	return true
}

func TestMoodStartsCalm(t *testing.T) {
	r := newMoodRun(testMood())
	for i, v := range r.until(30, 0, 0) {
		if !near(v, [3]float64{1, 0, 0}) {
			t.Fatalf("at %ds the mood is %v, want calm (1, 0, 0)", i, v)
		}
	}
	r.wantState(t, "mood_calm")
}

func TestMoodConfirmsThreat(t *testing.T) {
	r := newMoodRun(testMood())
	for i, v := range r.until(14, 1, 0) {
		if !near(v, [3]float64{1, 0, 0}) {
			t.Fatalf("%ds into threat the mood is %v, want still calm", i, v)
		}
	}
	r.wantState(t, "mood_calm")

	vs := r.until(15, 1, 0)
	r.wantState(t, "mood_threat")
	if want := [3]float64{math.Sqrt(7.0 / 8), math.Sqrt(1.0 / 8), 0}; !near(vs[0], want) {
		t.Fatalf("15s into threat the mood is %v, want the fade begun %v", vs[0], want)
	}
}

func TestMoodCrossfades(t *testing.T) {
	m := testMood()
	m.Confirm, m.Hold = 0, 0
	r := newMoodRun(m)

	vs := r.until(3, 1, 0)
	if h := math.Sqrt(0.5); !near(vs[3], [3]float64{h, h, 0}) {
		t.Fatalf("halfway through the fade the mood is %v, want equal power (%v each)", vs[3], h)
	}
	vs = append(vs, r.until(7, 1, 0)...)
	if !near(vs[7], [3]float64{0, 1, 0}) {
		t.Fatalf("after the fade the mood is %v, want (0, 1, 0)", vs[7])
	}

	// Fade back from halfway to calm, through recovering, so all three
	// sound at once for a while.
	r = newMoodRun(m)
	vs = r.until(3, 1, 0)
	vs = append(vs, r.until(4, 0, 0)...)
	r.wantState(t, "mood_recovering")
	if v := vs[4]; v[0] <= 0 || v[1] <= 0 || v[2] <= 0 {
		t.Fatalf("mid-fade the mood is %v, want all three sounding", v)
	}
	vs = append(vs, r.until(40, 0, 0)...)
	for i, v := range vs {
		if sum := v[0]*v[0] + v[1]*v[1] + v[2]*v[2]; math.Abs(sum-1) > 1e-9 {
			t.Fatalf("at %ds the mood is %v, whose squares sum to %v, want 1", i, v, sum)
		}
	}
}

func TestMoodHoldsThreat(t *testing.T) {
	m := testMood()
	m.Confirm = 0
	r := newMoodRun(m)

	r.until(19, 1, 0)
	r.wantState(t, "mood_threat")
	r.until(79, 0, 0)
	r.wantState(t, "mood_threat")
	r.until(80, 0, 0)
	r.wantState(t, "mood_recovering")
}

func TestThreatFlapDoesNotLeaveThreat(t *testing.T) {
	m := testMood()
	m.Confirm = 0
	r := newMoodRun(m)

	r.until(19, 1, 0)
	for _, step := range []struct {
		until  int64
		threat float64
	}{{29, 0}, {39, 1}, {49, 0}, {120, 1}} {
		for r.next <= step.until {
			r.until(r.next, step.threat, 0)
			r.wantState(t, "mood_threat")
		}
	}
}

func TestMoodSettlesToCalm(t *testing.T) {
	m := testMood()
	m.Confirm, m.Hold = 0, 0
	r := newMoodRun(m)

	r.until(0, 1, 0)
	r.wantState(t, "mood_threat")
	r.until(1, 0, 0)
	r.wantState(t, "mood_recovering")
	r.until(180, 0, 0)
	r.wantState(t, "mood_recovering")
	r.until(181, 0, 0)
	r.wantState(t, "mood_calm")
}

// Settle counts only once the mood is recovering, so the hold doesn't
// cut the recovering mood short.
func TestSettleCountsFromRecovering(t *testing.T) {
	for _, settle := range []float64{180, 30} {
		m := testMood()
		m.Confirm, m.Settle = 0, settle
		r := newMoodRun(m)

		r.until(19, 1, 0)
		r.until(79, 0, 0)
		r.wantState(t, "mood_threat")
		r.until(80, 0, 0)
		r.wantState(t, "mood_recovering")
		end := 80 + int64(settle)
		r.until(end-1, 0, 0)
		r.wantState(t, "mood_recovering")
		r.until(end, 0, 0)
		r.wantState(t, "mood_calm")
	}
}

func TestRecoveringInputExtendsSettle(t *testing.T) {
	r := newMoodRun(testMood())

	r.until(99, 0, 1)
	r.wantState(t, "mood_recovering")
	r.until(279, 0, 0)
	r.wantState(t, "mood_recovering")
	r.until(280, 0, 0)
	r.wantState(t, "mood_calm")
}

func TestRecoveringFromCalm(t *testing.T) {
	r := newMoodRun(testMood())

	// Recovering while threat is on, but not yet confirmed, isn't
	// recovering from anything.
	r.until(0, 1, 1)
	r.wantState(t, "mood_calm")
	r.until(1, 0, 1)
	r.wantState(t, "mood_recovering")
}

func TestThreatReturnsDuringRecovery(t *testing.T) {
	m := testMood()
	m.Hold = 0
	r := newMoodRun(m)

	r.until(15, 1, 0)
	r.wantState(t, "mood_threat")
	r.until(16, 0, 0)
	r.wantState(t, "mood_recovering")

	// Threat has to be confirmed again.
	r.until(31, 1, 0)
	r.wantState(t, "mood_recovering")
	r.until(32, 1, 0)
	r.wantState(t, "mood_threat")
}

func TestMoodClampsInputs(t *testing.T) {
	m := testMood()
	m.Confirm, m.Threshold = 0, 1
	r := newMoodRun(m)

	r.until(0, 3, 0)
	r.wantState(t, "mood_threat")
}

func TestMoodUsesTickTime(t *testing.T) {
	r := newMoodRun(testMood())
	in := map[string]float64{"threat": 1}

	r.engine.Process(1000, in)
	r.engine.Process(1005, in)
	r.engine.Process(1010, in)
	r.wantState(t, "mood_calm")
	r.engine.Process(1015, in)
	r.wantState(t, "mood_threat")

	// A long gap counts as no more than maxTickSeconds.
	r = newMoodRun(testMood())
	r.engine.Process(1000, in)
	r.engine.Process(1060, in)
	r.wantState(t, "mood_calm")
	r.engine.Process(1065, in)
	r.wantState(t, "mood_threat")
}

func TestMoodLeavesTheCallersInputsAlone(t *testing.T) {
	r := newMoodRun(testMood())
	inputs := map[string]float64{"threat": 1}
	r.engine.Process(1000, inputs)
	if len(inputs) != 1 {
		t.Fatalf("Process changed its inputs: %v", inputs)
	}
}

func TestInputsIncludesMood(t *testing.T) {
	th := moodTheme(testMood())
	th.Weather = []Weather{{Name: "storm", Input: "trouble", Build: 1, Clear: 1}}
	th.Sounds = append(th.Sounds, Sound{Name: "rain", Type: "continuous", Input: "storm"})
	if got, want := Inputs(th), []string{"trouble", "threat", "recovering"}; !slices.Equal(got, want) {
		t.Fatalf("Inputs = %v, want %v", got, want)
	}

	m := testMood()
	m.Recovering = ""
	if got, want := Inputs(moodTheme(m)), []string{"threat"}; !slices.Equal(got, want) {
		t.Fatalf("without recovering, Inputs = %v, want %v", got, want)
	}
}

func TestMoodSurvivesReload(t *testing.T) {
	m := testMood()
	m.Confirm = 0
	r := newMoodRun(m)
	before := r.until(9, 1, 0)

	m.Crossfade = 20
	r.engine.Reload(moodTheme(m))
	r.wantState(t, "mood_threat")
	after := r.until(10, 1, 0)
	if !near(after[0], before[9]) {
		t.Fatalf("the mood went from %v to %v over a reload, want it to carry on", before[9], after[0])
	}
}

func TestMoodDroppedWithMood(t *testing.T) {
	m := testMood()
	m.Confirm = 0
	r := newMoodRun(m)
	r.until(9, 1, 0)

	th := moodTheme(m)
	th.Mood = nil
	r.engine.Reload(th)
	r.until(10, 1, 0)
	if v := r.values(); v != [3]float64{} {
		t.Fatalf("without a mood, its inputs read %v, want none", v)
	}

	// Brought back, the mood starts again from calm.
	m.Confirm = 15
	r.engine.Reload(moodTheme(m))
	r.until(11, 1, 0)
	r.wantState(t, "mood_calm")
	if v := r.values(); !near(v, [3]float64{1, 0, 0}) {
		t.Fatalf("a new mood reads %v, want calm (1, 0, 0)", v)
	}
}

// play plays one second of a mood run with the inputs given, which may
// leave threat out, and returns the mood's values.
func (r *moodRun) play(inputs map[string]float64) [3]float64 {
	r.engine.Process(1000+r.next, inputs)
	r.next++
	return r.values()
}

// A mapping that doesn't bind the mood's threat input leaves the mood
// silent, and its timers where they were.
func TestMoodSilentWithoutThreat(t *testing.T) {
	r := newMoodRun(testMood())
	for i := 0; i < 5; i++ {
		if v := r.play(map[string]float64{"recovering": 1}); !near(v, [3]float64{}) {
			t.Fatalf("at %ds without threat the mood is %v, want silent", i, v)
		}
	}

	// Threat on for 10 seconds, then gone for 30: the confirm timer
	// waits, and carries on when threat comes back.
	r = newMoodRun(testMood())
	r.until(9, 1, 0)
	for i := 0; i < 30; i++ {
		if v := r.play(map[string]float64{}); !near(v, [3]float64{}) {
			t.Fatalf("with threat gone the mood is %v, want silent", v)
		}
	}
	r.wantState(t, "mood_calm")
	r.play(map[string]float64{"threat": 1})
	r.play(map[string]float64{"threat": 1})
	r.play(map[string]float64{"threat": 1})
	r.play(map[string]float64{"threat": 1})
	r.play(map[string]float64{"threat": 1})
	r.wantState(t, "mood_calm")
	r.play(map[string]float64{"threat": 1})
	r.wantState(t, "mood_threat")
}

// When threat appears, the mood fades in, calm, over crossfade seconds.
func TestMoodFadesInWhenThreatAppears(t *testing.T) {
	r := newMoodRun(testMood())
	r.play(map[string]float64{})
	for i := 1; i <= 10; i++ {
		v := r.play(map[string]float64{"threat": 0})
		want := [3]float64{math.Min(1, float64(i)/8), 0, 0}
		if !near(v, want) {
			t.Fatalf("%ds after threat appeared the mood is %v, want %v", i, v, want)
		}
	}
}

// Threat bound but at 0 is calm at once, as before.
func TestMoodCalmWithThreatAtZero(t *testing.T) {
	r := newMoodRun(testMood())
	if v := r.play(map[string]float64{"threat": 0}); !near(v, [3]float64{1, 0, 0}) {
		t.Fatalf("with threat at 0 the mood is %v, want calm", v)
	}
}
