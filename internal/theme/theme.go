package theme

import (
	"bytes"
	"fmt"
	"io/fs"
	"math/rand"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/metrics"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/scheduler"
	"gopkg.in/yaml.v3"
)

// maxTickSeconds bounds how large a single Process() step's elapsed time can
// be treated as. Without this, a long pause between records (e.g. a dropped
// connection) would otherwise be interpreted as one huge tick and unleash a
// flood of catch-up events instead of naturally resuming.
const maxTickSeconds = 10.0

// Theme is a set of sounds driven by abstract, source-independent inputs
// (named 0..1 values such as "activity" or "trouble"). Which data source
// feeds each input, and how it's scaled into 0..1, is a mapping's job (see
// internal/mapping), so one theme can be played from any source.
//
// Weather derives inputs of its own from those, with their own slow life,
// for sounds to use alongside the rest (see weather.go), and a mood turns
// two of them into inputs for music that suits how things are going (see
// mood.go).
//
// OptionalInputs names inputs a mapping may leave out, such as ones only
// some sources can provide. Sounds on one that isn't bound stay at their
// minimum, so they're silent if that's 0.
type Theme struct {
	Name           string    `yaml:"name"`
	OptionalInputs []string  `yaml:"optional_inputs"`
	Weather        []Weather `yaml:"weather"`
	Mood           *Mood     `yaml:"mood"`
	Sounds         []Sound   `yaml:"sounds"`

	// Files is where the theme's sample groups are: on disk (nil), or
	// built into the binary.
	Files fs.FS `yaml:"-"`
}

// FS returns where the theme's sample groups are.
func (t Theme) FS() fs.FS {
	if t.Files == nil {
		return assets.Disk{}
	}
	return t.Files
}

type Range struct {
	Min float64 `yaml:"min"`
	Max float64 `yaml:"max"`
}

// Sound describes one behaviour. Type selects the scheduling primitive
// ("probabilistic", "continuous", "flock" or "crowd", see flock.go and
// crowd.go); Output selects how that primitive is realised: "note"
// (default for probabilistic, flock and crowd) and "cc" (default for
// continuous) emit MIDI-style events for the SoundFont backend, while
// "sample" and "sample_loop" emit event.Sample values for the WAV sample
// player. A "sample_loop" sound's ramped value (min_value..max_value) is
// used directly as loop gain, so two sample_loop sounds sharing an input
// with opposite min/max ramps crossfade against each other.
//
// A probabilistic sound's events otherwise all happen as the tick that
// produced them is processed, so several in one tick sound together, on a
// beat set by how often the source reports. Spread scatters them at random
// across the time until the next tick (about a second, for most sources)
// instead.
//
// Program (and optionally Bank) picks the instrument a note or cc sound's
// channel plays with, on a SoundFont or General MIDI synth: 0 is a piano,
// 32 an acoustic bass, and so on (see `soundscape soundfont presets`).
// It's a property of the channel, so sounds sharing a channel must agree.
type Sound struct {
	Name        string  `yaml:"name"`
	Type        string  `yaml:"type"`
	Output      string  `yaml:"output"`
	Channel     int     `yaml:"channel"`
	Input       string  `yaml:"input"`
	Rate        *Rate   `yaml:"rate"`
	Velocity    *Range  `yaml:"velocity"`
	Notes       []int   `yaml:"notes"`
	DurationMs  int     `yaml:"duration_ms"`
	Controller  int     `yaml:"controller"`
	MinValue    float64 `yaml:"min_value"`
	MaxValue    float64 `yaml:"max_value"`
	SampleGroup string  `yaml:"sample_group"`
	Pitch       float64 `yaml:"pitch"`
	PitchJitter *Range  `yaml:"pitch_jitter"`
	Spread      bool    `yaml:"spread"`
	// Muffle names an input that low-passes a sample_loop, from 0
	// (open) to 1 (as though from another room), such as the mood's
	// mood_thin.
	Muffle string `yaml:"muffle"`
	// Trigger "events" plays a probabilistic sound once for each event
	// on its input, with MinGap seconds between sounds and at most
	// MaxQueued waiting (see events.go).
	Trigger   string  `yaml:"trigger"`
	MinGap    float64 `yaml:"min_gap"`
	MaxQueued int     `yaml:"max_queued"`
	Program   *int    `yaml:"program"`
	Bank      int     `yaml:"bank"`

	// Flock and crowd settings; see flock.go and crowd.go.
	Size     *Range  `yaml:"size"`
	Pass     *Range  `yaml:"pass"`
	CallRate float64 `yaml:"call_rate"`
}

type Rate struct {
	Min float64 `yaml:"min"`
	Max float64 `yaml:"max"`
}

type Engine struct {
	mu       sync.Mutex
	theme    Theme
	output   output.Output
	rng      *rand.Rand
	lastTick int64

	// clock is seconds of soundscape time: the sum of every tick's dt,
	// which is what flocks are timed against.
	clock   float64
	flocks  []*flock
	crowds  map[string]*crowd        // by sound name
	weather map[string]*weatherState // by weather name
	mood    *moodState

	// programsSent is whether the theme's instruments have been selected
	// since it was loaded.
	programsSent bool

	// after runs f once d has passed; time.AfterFunc, except in tests.
	after func(d time.Duration, f func())
	// now tells the time events are due by; time.Now, except in tests.
	now func() time.Time

	// eventInputs are the inputs events drive, and pacers the queues of
	// the sounds that play for them, by name (see events.go).
	eventInputs map[string]bool
	pacers      map[string]*pacer
}

// Load reads the theme at file in fsys (assets.Disk{} for the filesystem).
func Load(fsys fs.FS, file string) (Theme, error) {
	b, err := fs.ReadFile(fsys, file)
	if err != nil {
		return Theme{}, err
	}
	// Strict decoding, so a misspelt key - or a theme still in the old
	// format with sources/metric, which now belong in a mapping - is an
	// error instead of a silently ignored field.
	var t Theme
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&t); err != nil {
		return Theme{}, fmt.Errorf("%s: %w", file, err)
	}
	if t.Name == "" {
		return Theme{}, fmt.Errorf("theme name is required")
	}

	// sample_group paths are conventionally relative to the theme file
	// itself, so a theme directory stays self-contained wherever it's run
	// from. Paths in an fs.FS are slash-separated, which the OS takes
	// too.
	baseDir := path.Dir(filepath.ToSlash(file))
	for i, sound := range t.Sounds {
		if sound.SampleGroup != "" && !filepath.IsAbs(sound.SampleGroup) {
			t.Sounds[i].SampleGroup = path.Join(baseDir, sound.SampleGroup)
		}
	}
	if _, onDisk := fsys.(assets.Disk); !onDisk {
		t.Files = fsys
	}

	return t, nil
}

// NewEngine builds an Engine whose randomness is seeded from the current
// time, suitable for live operation where every run should sound different.
func NewEngine(t Theme, out output.Output) *Engine {
	return NewEngineWithSeed(t, out, time.Now().UnixNano())
}

// NewEngineWithSeed builds an Engine with a fixed random seed, so that
// probabilistic behaviours (and tests that depend on them) are reproducible.
func NewEngineWithSeed(t Theme, out output.Output, seed int64) *Engine {
	return &Engine{
		theme:   t,
		output:  out,
		rng:     rand.New(rand.NewSource(seed)),
		crowds:  make(map[string]*crowd),
		weather: make(map[string]*weatherState),
		after:   func(d time.Duration, f func()) { time.AfterFunc(d, f) },
		now:     time.Now,
	}
}

// UseClock makes the engine time its delayed events (spread, flocks,
// crowds) by c, such as a virtual clock when rendering faster than real
// time. The default is the wall clock.
func (e *Engine) UseClock(c clock.Clock) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.after = c.AfterFunc
	e.now = c.Now
}

// Reload swaps in a new theme definition (e.g. for hot-reloading an edited
// theme file). It's the caller's responsibility to
// validate the new theme first (see Validate) — Reload doesn't check.
func (e *Engine) Reload(t Theme) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.theme = t
	e.programsSent = false
	e.forgetCrowds()
	e.forgetWeather()
	// A mood carries on with its new settings, unless it's gone.
	if t.Mood == nil {
		e.mood = nil
	}
}

// Inputs returns the distinct input names a theme needs from its mapping,
// in order of first use: those its weather, mood and sounds use, apart
// from the ones its weather and mood provide.
func Inputs(t Theme) []string {
	seen := make(map[string]bool)
	for _, w := range t.Weather {
		seen[w.Name] = true
	}
	if t.Mood != nil {
		for _, name := range MoodProvides {
			seen[name] = true
		}
	}
	var names []string
	use := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	for _, w := range t.Weather {
		use(w.Input)
	}
	if t.Mood != nil {
		use(t.Mood.Threat)
		use(t.Mood.Recovering)
		use(t.Mood.Fresh)
	}
	for _, sound := range t.Sounds {
		use(sound.Input)
		use(sound.Muffle)
	}
	return names
}

// Required returns the inputs a mapping must provide: Inputs, apart from
// the theme's optional ones.
func Required(t Theme) []string {
	var names []string
	for _, name := range Inputs(t) {
		if !slices.Contains(t.OptionalInputs, name) {
			names = append(names, name)
		}
	}
	return names
}

// Process advances the theme by one tick. inputs holds the theme's input
// values, each already conditioned into 0..1 (see mapping.Conditioner); a
// missing input reads as 0.
func (e *Engine) Process(timestamp int64, inputs map[string]float64) {
	e.mu.Lock()
	defer e.mu.Unlock()

	dt := 1.0
	if e.lastTick != 0 {
		if d := float64(timestamp - e.lastTick); d > 0 {
			dt = d
		}
	}
	if dt > maxTickSeconds {
		dt = maxTickSeconds
	}
	e.lastTick = timestamp
	e.clock += dt

	inputs = e.applyMood(e.applyWeather(inputs, dt), dt)
	if obs, ok := e.output.(output.InputObserver); ok {
		in := make(map[string]float64, len(inputs))
		for k, v := range inputs {
			in[k] = metrics.Clamp(v, 0, 1)
		}
		obs.OnInputs(time.Unix(timestamp, 0), in)
	}

	if !e.programsSent {
		e.sendPrograms()
		e.programsSent = true
	}

	for _, sound := range e.theme.Sounds {
		value := metrics.Clamp(inputs[sound.Input], 0, 1)

		switch sound.Type {
		case "probabilistic":
			e.processProbabilistic(sound, value, dt)
		case "continuous":
			e.processContinuous(sound, value, metrics.Clamp(inputs[sound.Muffle], 0, 1))
		case "flock":
			e.launchFlocks(sound, value, dt)
		case "crowd":
			e.processCrowd(sound, value, dt)
		default:
			fmt.Printf("warning: unknown sound type %q\n", sound.Type)
		}
	}
	e.advanceFlocks(inputs, dt)
}

// sendPrograms selects each channel's instrument, for the channels the
// theme sets one on. Validate makes sure sounds sharing a channel agree, so
// the first one to set it is enough.
func (e *Engine) sendPrograms() {
	done := make(map[int]bool)
	for _, sound := range e.theme.Sounds {
		if sound.Program == nil || done[sound.Channel] {
			continue
		}
		done[sound.Channel] = true
		_ = e.output.Send(event.Program{Channel: sound.Channel, Bank: sound.Bank, Program: *sound.Program})
	}
}

// processProbabilistic treats sound.Rate as an expected number of events per
// second (not a per-tick probability) and draws an event count from a
// Poisson process, so a tick can naturally produce zero, one, or several
// events instead of at most one.
func (e *Engine) processProbabilistic(sound Sound, value float64, dt float64) {
	if sound.Rate == nil || e.eventDriven(sound) || !playable(sound) {
		return
	}

	ratePerSecond := metrics.Lerp(sound.Rate.Min, sound.Rate.Max, value)
	lambda := ratePerSecond * dt
	count := scheduler.PoissonCount(e.rng, lambda)

	for i := 0; i < count; i++ {
		var delay time.Duration
		if sound.Spread {
			delay = time.Duration(e.rng.Float64() * dt * float64(time.Second))
		}
		ev, _ := e.call(sound, value)
		if delay == 0 {
			_ = e.output.Send(ev)
			continue
		}
		// Everything random is decided above, under e.mu; only the send
		// waits, and the backends are safe to call from another goroutine.
		e.after(delay, func() { _ = e.output.Send(ev) })
	}
}

// playable says whether a probabilistic sound has anything to play: a
// sample group, or notes.
func playable(sound Sound) bool {
	if sound.Output == "sample" {
		return sound.SampleGroup != ""
	}
	return len(sound.Notes) > 0
}

// call makes one of a probabilistic sound's calls, a note or a sample, at
// the loudness value (0..1) gives it. ok is false for a sound with
// nothing to play. The caller holds mu.
func (e *Engine) call(sound Sound, value float64) (ev event.Event, ok bool) {
	if !playable(sound) {
		return nil, false
	}

	velocity := 80.0
	if sound.Velocity != nil {
		velocity = metrics.Lerp(sound.Velocity.Min, sound.Velocity.Max, value)
	}

	duration := sound.DurationMs
	if duration <= 0 {
		duration = 300
	}

	if sound.Output == "sample" {
		pitch := 1.0
		if sound.PitchJitter != nil {
			pitch = metrics.Lerp(sound.PitchJitter.Min, sound.PitchJitter.Max, e.rng.Float64())
		}
		// A little random pan spread keeps repeated triggers (many
		// birds in a flock) from all sounding like the same point.
		pan := (e.rng.Float64()*2 - 1) * 0.4

		return event.Sample{
			Actor:      sound.Name,
			Channel:    sound.Channel,
			Group:      sound.SampleGroup,
			Pitch:      pitch,
			Velocity:   velocity,
			Pan:        pan,
			DurationMs: duration,
		}, true
	}
	return event.Note{
		Actor:      sound.Name,
		Channel:    sound.Channel,
		Pitch:      sound.Notes[e.rng.Intn(len(sound.Notes))],
		Velocity:   int(velocity),
		DurationMs: duration,
	}, true
}

func (e *Engine) processContinuous(sound Sound, value, muffle float64) {
	v := metrics.Lerp(sound.MinValue, sound.MaxValue, value)

	if sound.Output == "sample_loop" {
		if sound.SampleGroup == "" {
			return
		}
		pitch := sound.Pitch
		if pitch <= 0 {
			pitch = 1
		}
		_ = e.output.Send(event.Sample{
			Actor:    sound.Name,
			Channel:  sound.Channel,
			Group:    sound.SampleGroup,
			Loop:     true,
			Pitch:    pitch,
			Velocity: v,
			Muffle:   muffle,
		})
		return
	}

	_ = e.output.Send(event.Control{
		Actor:      sound.Name,
		Channel:    sound.Channel,
		Controller: sound.Controller,
		Value:      v,
	})
}
