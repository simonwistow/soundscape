package theme

import (
	"log"
	"math"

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
//     to the next.
//
// The mood starts calm. It provides three inputs, mood_calm, mood_threat
// and mood_recovering, for sounds such as sample_loop beds to follow.
// Each is from 0 to 1, and their squares sum to 1, so three beds with the
// same gain crossfade at equal power. While the threat input is missing
// from the mapping, all three are 0, so a theme's beds are silent with a
// mapping that doesn't bind it.
type Mood struct {
	Threat     string  `yaml:"threat"`
	Recovering string  `yaml:"recovering"`
	Threshold  float64 `yaml:"threshold"`
	Confirm    float64 `yaml:"confirm"`
	Hold       float64 `yaml:"hold"`
	Settle     float64 `yaml:"settle"`
	Crossfade  float64 `yaml:"crossfade"`
}

// MoodInputs are the inputs a mood provides, in the order of its states.
var MoodInputs = []string{"mood_calm", "mood_threat", "mood_recovering"}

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

	// level is how far the mood as a whole has faded in, from 0 to 1. It
	// drops to 0 while threat is missing, and fades in again over
	// crossfade once it's back.
	level float64
}

func newMoodState() *moodState {
	return &moodState{current: moodCalm, threatFor: -1, clearFor: -1, quietFor: -1, weights: [3]float64{1, 0, 0}, level: 1}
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

	all := make(map[string]float64, len(inputs)+len(MoodInputs))
	for k, v := range inputs {
		all[k] = v
	}
	if _, ok := inputs[m.Threat]; !ok {
		st.level = 0
		for _, name := range MoodInputs {
			all[name] = 0
		}
		return all
	}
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
		all[name] = math.Sqrt(st.weights[i]) * st.level
	}
	return all
}

var moodNames = []string{"calm", "threat", "recovering"}
