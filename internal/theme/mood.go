package theme

import (
	"log"
	"math"
	"slices"

	"github.com/simonwistow/soundscape/internal/metrics"
)

// Mood turns two of the mapping's inputs into music for the state things
// are in, as a game's music turns tense when there's danger: calm while
// all is well, threat while something is wrong, and recovering once it's
// been put right but before all is known to be well again.
//
//   - threat is the input that means something is wrong, and recovering
//     (optional) the one that means it's been put right but isn't yet
//     confirmed; each is on at or above threshold, after clamping to 0..1;
//   - confirm is how many seconds threat must stay on before the mood
//     turns to threat, so a blip doesn't;
//   - hold is how many seconds threat must stay off before the mood
//     leaves threat for recovering, so a flapping alert doesn't flap the
//     music;
//   - settle is how many seconds both must stay off, once the mood is
//     recovering, before it turns calm: the wait before the lights turn
//     green. recovering coming on starts it again;
//   - crossfade is how many seconds the music takes to fade from one mood
//     to the next;
//   - fresh (optional) is the input that says how much of the data is
//     current, from 0 (none) to 1 (all), such as the mean of each
//     source's fresh metric. While it's 1 the music plays in full; below
//     1 it drops to thin (default 0.5) and mood_thin rises to 1, for a
//     bed's muffle; at 0 the music goes, so silence means "we can't
//     see", not "all is well". It moves over fade seconds (default 5).
//     Unbound, the data counts as current.
//
// The mood starts calm. It provides three inputs, mood_calm, mood_threat
// and mood_recovering, for sounds such as sample_loop beds to follow.
// Each is from 0 to 1, and their squares sum to 1, so three beds with the
// same gain crossfade at equal power (scaled down together while fresh
// says data is missing). It also provides mood_thin, for muffling the
// beds while some data is stale. While the threat input is missing from
// the mapping, all four are 0, so a theme's beds are silent with a
// mapping that doesn't bind it.
type Mood struct {
	Threat     string  `yaml:"threat"`
	Recovering string  `yaml:"recovering"`
	Threshold  float64 `yaml:"threshold"`
	Confirm    float64 `yaml:"confirm"`
	Hold       float64 `yaml:"hold"`
	Settle     float64 `yaml:"settle"`
	Crossfade  float64 `yaml:"crossfade"`
	Fresh      string  `yaml:"fresh"`
	Thin       float64 `yaml:"thin"`
	Fade       float64 `yaml:"fade"`
}

// Defaults for a mood's thin and fade.
const (
	defaultThin = 0.5
	defaultFade = 5.0
)

// MoodThin is the input a mood with fresh provides for muffling its
// beds: 0 while all the data is current, rising to 1 while some isn't.
const MoodThin = "mood_thin"

// MoodInputs are the mood's states' inputs, in the order of its states.
var MoodInputs = []string{"mood_calm", "mood_threat", "mood_recovering"}

// MoodProvides is every input a mood provides: its states', and
// MoodThin.
var MoodProvides = append(slices.Clone(MoodInputs), MoodThin)

const (
	moodCalm = iota
	moodThreat
	moodRecovering
)

type moodState struct {
	current int

	// How long threat has been on, threat has been off, and both have
	// been off, or -1 while they haven't. Each counts from the tick that
	// first saw it, except that quietFor starts again when the mood turns
	// to recovering.
	threatFor, clearFor, quietFor float64

	// weights is how far each mood has faded in; they sum to 1.
	weights [3]float64

	// fresh is how loud the music is for how current the data is: 1,
	// thin or 0, reached over fade seconds; thin is mood_thin.
	fresh, thin float64

	// level is how far the mood as a whole has faded in, from 0 to 1. It
	// drops to 0 while threat is missing, and fades in again over
	// crossfade once it's back.
	level float64
}

func newMoodState() *moodState {
	return &moodState{current: moodCalm, threatFor: -1, clearFor: -1, quietFor: -1, weights: [3]float64{1, 0, 0}, level: 1, fresh: 1}
}

// since advances a timer by dt while on, starting it from 0, and stops it
// while off.
func since(timer *float64, on bool, dt float64) {
	switch {
	case !on:
		*timer = -1
	case *timer < 0:
		*timer = 0
	default:
		*timer += dt
	}
}

// applyMood advances the mood by dt seconds and returns inputs with its
// values added, leaving inputs itself alone.
//
// While the threat input is missing, as it is under a mapping that
// doesn't bind it, the mood is silent: all three values are 0, and its
// state waits where it was. The mapping always provides every input it
// binds, so this lasts as long as the mapping does.
func (e *Engine) applyMood(inputs map[string]float64, dt float64) map[string]float64 {
	m := e.theme.Mood
	if m == nil {
		return inputs
	}
	st := e.mood
	if st == nil {
		st = newMoodState()
		e.mood = st
	}

	all := make(map[string]float64, len(inputs)+len(MoodProvides))
	for k, v := range inputs {
		all[k] = v
	}
	if _, ok := inputs[m.Threat]; !ok {
		st.level = 0
		for _, name := range MoodProvides {
			all[name] = 0
		}
		return all
	}
	st.applyFresh(m, inputs, dt)
	all[MoodThin] = st.thin
	st.level = metrics.Clamp(st.level+dt/m.Crossfade, 0, 1)

	threat := metrics.Clamp(inputs[m.Threat], 0, 1) >= m.Threshold
	recovering := m.Recovering != "" && metrics.Clamp(inputs[m.Recovering], 0, 1) >= m.Threshold
	since(&st.threatFor, threat, dt)
	since(&st.clearFor, !threat, dt)
	since(&st.quietFor, !threat && !recovering, dt)

	next := st.current
	switch st.current {
	case moodCalm:
		if st.threatFor >= m.Confirm {
			next = moodThreat
		} else if recovering && !threat {
			next = moodRecovering
		}
	case moodThreat:
		if st.clearFor >= m.Hold {
			next = moodRecovering
		}
	case moodRecovering:
		if st.threatFor >= m.Confirm {
			next = moodThreat
		} else if st.quietFor >= m.Settle {
			next = moodCalm
		}
	}
	if next == moodRecovering && st.current != moodRecovering && st.quietFor > 0 {
		// Settle counts only once the mood is recovering, so time spent
		// in hold doesn't cut recovering short.
		st.quietFor = 0
	}
	if next != st.current {
		log.Printf("mood: %s -> %s", moodNames[st.current], moodNames[next])
		st.current = next
	}

	// The current mood fades in, and the others out, over crossfade
	// seconds.
	step := dt / m.Crossfade
	total := 0.0
	for i := range st.weights {
		if i == st.current {
			st.weights[i] = metrics.Clamp(st.weights[i]+step, 0, 1)
		} else {
			st.weights[i] = metrics.Clamp(st.weights[i]-step, 0, 1)
		}
		total += st.weights[i]
	}

	for i, name := range MoodInputs {
		st.weights[i] /= total
		// The sample player's gain is linear, so the square root of each
		// weight makes an equal-power crossfade.
		all[name] = math.Sqrt(st.weights[i]) * st.level * st.fresh
	}
	return all
}

// applyFresh moves the music's loudness and mood_thin towards what the
// fresh input calls for, over fade seconds.
func (st *moodState) applyFresh(m *Mood, inputs map[string]float64, dt float64) {
	fresh := 1.0
	if v, ok := inputs[m.Fresh]; ok && m.Fresh != "" {
		fresh = metrics.Clamp(v, 0, 1)
	}
	thin := m.Thin
	if thin == 0 {
		thin = defaultThin
	}
	fade := m.Fade
	if fade == 0 {
		fade = defaultFade
	}
	// A mean of whole sources' 0s and 1s is exact, but leave room for
	// smoothing.
	const near = 1e-6
	level, muffle := 1.0, 0.0
	switch {
	case fresh <= near:
		level, muffle = 0, 1
	case fresh < 1-near:
		level, muffle = thin, 1
	}
	step := dt / fade
	st.fresh = towards(st.fresh, level, step)
	st.thin = towards(st.thin, muffle, step)
}

// towards moves v by at most step towards target.
func towards(v, target, step float64) float64 {
	if v < target {
		return math.Min(v+step, target)
	}
	return math.Max(v-step, target)
}

var moodNames = []string{"calm", "threat", "recovering"}
