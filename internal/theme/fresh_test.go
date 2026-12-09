package theme

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/event"
)

// freshRun plays a mood theme with a fresh input, and gauges for the
// three mood inputs and mood_thin.
type freshRun struct {
	engine *Engine
	out    *recordingOutput
	next   int64
}

func newFreshRun(m Mood) *freshRun {
	th := moodTheme(m)
	th.Sounds = append(th.Sounds, Sound{
		Name: "gauge-thin", Type: "continuous", Input: MoodThin, Controller: 9, MinValue: 0, MaxValue: 1,
	})
	out := &recordingOutput{}
	return &freshRun{engine: NewEngineWithSeed(th, out, 1), out: out}
}

func freshMood() Mood {
	m := testMood()
	m.Fresh = "fresh"
	m.Fade = 4
	return m
}

// until plays each second up to t, calm (no threat), with fresh at the
// value given, and returns the calm bed's value and mood_thin after the
// last second.
func (r *freshRun) until(t int64, fresh float64) (calm, thin float64) {
	for ; r.next <= t; r.next++ {
		r.engine.Process(1000+r.next, map[string]float64{"threat": 0, "recovering": 0, "fresh": fresh})
	}
	evs := r.out.events[len(r.out.events)-4:]
	return evs[0].(event.Control).Value, evs[3].(event.Control).Value
}

func TestFreshMoodPlaysInFull(t *testing.T) {
	r := newFreshRun(freshMood())
	calm, thin := r.until(30, 1)
	if calm != 1 || thin != 0 {
		t.Fatalf("calm %v, thin %v with every source fresh; want 1 and 0", calm, thin)
	}
}

// With some sources stale, the music drops to thin and is muffled.
func TestStaleSourceThinsTheMood(t *testing.T) {
	r := newFreshRun(freshMood())
	r.until(30, 1)
	calm, thin := r.until(31, 0.75)
	if calm >= 1 || calm <= 0.5 {
		t.Errorf("calm %v a second after a source went stale; want it on its way down", calm)
	}
	calm, thin = r.until(40, 0.75)
	if math.Abs(calm-0.5) > 1e-9 || thin != 1 {
		t.Fatalf("calm %v, thin %v with a source stale; want 0.5 (the default thin) and 1", calm, thin)
	}
}

func TestThinIsConfigurable(t *testing.T) {
	m := freshMood()
	m.Thin = 0.3
	r := newFreshRun(m)
	if calm, _ := r.until(40, 0.5); math.Abs(calm-0.3) > 1e-9 {
		t.Fatalf("calm %v with thin 0.3 and a source stale; want 0.3", calm)
	}
}

// With every source stale, the music goes.
func TestAllStaleSilencesTheMood(t *testing.T) {
	r := newFreshRun(freshMood())
	r.until(30, 1)
	if calm, _ := r.until(40, 0); calm != 0 {
		t.Fatalf("calm %v with every source stale; want 0", calm)
	}
}

// When data comes back, the music fades back in over fade seconds.
func TestMoodFadesBackInWhenFresh(t *testing.T) {
	r := newFreshRun(freshMood())
	r.until(30, 0)
	calm, _ := r.until(32, 1)
	if math.Abs(calm-0.5) > 1e-9 {
		t.Errorf("calm %v halfway through a 4s fade back; want 0.5", calm)
	}
	calm, thin := r.until(34, 1)
	if calm != 1 || thin != 0 {
		t.Errorf("calm %v, thin %v once faded back; want 1 and 0", calm, thin)
	}
}

// A mapping that doesn't bind fresh, such as simulate's, leaves the mood
// as it always was.
func TestUnboundFreshLeavesTheMoodAlone(t *testing.T) {
	r := newFreshRun(freshMood())
	for ; r.next <= 30; r.next++ {
		r.engine.Process(1000+r.next, map[string]float64{"threat": 0, "recovering": 0})
	}
	evs := r.out.events[len(r.out.events)-4:]
	if calm, thin := evs[0].(event.Control).Value, evs[3].(event.Control).Value; calm != 1 || thin != 0 {
		t.Fatalf("calm %v, thin %v without fresh; want 1 and 0", calm, thin)
	}
}

func TestFreshIsAnInputMoodThinIsProvided(t *testing.T) {
	th := moodTheme(freshMood())
	th.OptionalInputs = []string{"fresh"}
	in := Inputs(th)
	if !slices.Contains(in, "fresh") {
		t.Errorf("Inputs %v lacks the mood's fresh", in)
	}
	if slices.Contains(in, MoodThin) {
		t.Errorf("Inputs %v asks the mapping for %s, which the mood provides", in, MoodThin)
	}
}

func TestValidateFresh(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Mood)
		want string
	}{
		{"fresh is the mood's own", func(m *Mood) { m.Fresh = MoodThin }, "fresh \"mood_thin\" is one of the mood's own inputs"},
		{"fresh is threat", func(m *Mood) { m.Fresh = "threat" }, "fresh must differ from threat"},
		{"thin too high", func(m *Mood) { m.Thin = 1 }, "invalid thin"},
		{"thin negative", func(m *Mood) { m.Thin = -0.1 }, "invalid thin"},
		{"negative fade", func(m *Mood) { m.Fade = -1 }, "fade can't be negative"},
		{"thin without fresh", func(m *Mood) { m.Fresh = ""; m.Thin = 0.4 }, "thin and fade are for fresh"},
	} {
		m := freshMood()
		tc.edit(&m)
		th := moodTheme(m)
		errs := Validate(th)
		if !slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), tc.want) }) {
			t.Errorf("%s: want an error containing %q, got %v", tc.name, tc.want, errs)
		}
	}
	if errs := Validate(moodTheme(freshMood())); len(errs) != 0 {
		t.Errorf("a good fresh mood: %v", errs)
	}
}

// A sample_loop's muffle: names an input that low-passes it.
func TestSampleLoopMuffleFollowsItsInput(t *testing.T) {
	out := &recordingOutput{}
	th := Theme{Name: "t", Sounds: []Sound{{
		Name: "bed", Type: "continuous", Output: "sample_loop", Input: "level", Muffle: "dull",
		SampleGroup: "samples/bed", MinValue: 0, MaxValue: 1,
	}}}
	e := NewEngineWithSeed(th, out, 1)
	e.Process(1000, map[string]float64{"level": 1, "dull": 0.6})
	got := out.events[len(out.events)-1].(event.Sample)
	if got.Muffle != 0.6 {
		t.Fatalf("muffle %v, want 0.6", got.Muffle)
	}
	if !slices.Contains(Inputs(th), "dull") {
		t.Errorf("Inputs %v lacks the muffle input", Inputs(th))
	}
}

func TestMuffleIsForSampleLoops(t *testing.T) {
	th := Theme{Name: "t", Sounds: []Sound{{
		Name: "gauge", Type: "continuous", Input: "level", Muffle: "dull", MinValue: 0, MaxValue: 1,
	}}}
	errs := Validate(th)
	if !slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), "muffle is for sample_loop") }) {
		t.Fatalf("want a muffle error, got %v", errs)
	}
}

// A theme whose mood doesn't opt in plays on in full even with every
// source stale, and provides no muffle.
func TestMoodWithoutFreshIgnoresStaleData(t *testing.T) {
	r := newFreshRun(testMood())
	calm, thin := r.until(30, 0)
	if calm != 1 || thin != 0 {
		t.Fatalf("calm %v, thin %v for a mood without fresh, all data stale; want 1 and 0", calm, thin)
	}
}
