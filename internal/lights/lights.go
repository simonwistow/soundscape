// Package lights drives coloured lights from the same telemetry that
// drives the soundscape. A lights file (see Config) binds each fixture to
// a channel, a theme input or the input a sound follows, and a palette;
// the engine eases each fixture towards its palette colour and hands
// frames to drivers, which know about Hue bulbs, LED strips or a
// terminal. The engine knows about none of them.
package lights

import (
	"context"
	"log"
	"maps"
	"math"
	"reflect"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
)

const (
	// colorDeadband is the smallest colour change worth sending, in
	// OKLab: about a just-noticeable difference.
	colorDeadband = 0.02
	// brightnessDeadband is the smallest brightness change worth sending.
	brightnessDeadband = 0.01
)

// Options are how a lights output runs, beyond its file.
type Options struct {
	// Preview sends every fixture to the console driver instead of its
	// own, to try a config without the hardware.
	Preview bool
	// Sounds is each theme sound's input, by sound name, for bindings to
	// sounds.
	Sounds map[string]string
}

// Lights is a lights output: it takes the theme's inputs each tick (see
// output.InputObserver) and keeps its fixtures showing them.
type Lights struct {
	mu      sync.Mutex
	cfg     Config
	preview bool
	sounds  map[string]string

	drivers []Driver
	owner   map[string]Driver
	info    map[string]FixtureInfo

	state map[string]*fixtureState // by fixture name
	last  time.Time

	// now is the time pulses are drawn at; time.Now, except in tests.
	now func() time.Time
	// stopPulses ends the pulse loop, when one is running.
	stopPulses chan struct{}
	pulsesDone chan struct{}
}

type fixtureState struct {
	value   float64 // an ambient binding's eased value
	started bool
	level   float64 // a pulse binding's flash, as of levelAt
	levelAt time.Time
	flashes []flash // flashes held back by the config's delay
	sent    *Pixel  // the last pixel sent, if any
	sentAt  time.Time
}

// flash is a pulse to show at a time.
type flash struct {
	at        time.Time
	intensity float64
}

// maxFlashes bounds the flashes waiting on a delay, against a flood.
const maxFlashes = 256

const (
	// pulseTick is how often pulses are drawn: faster than the 25 Hz the
	// Hue Entertainment API shows.
	pulseTick = 25 * time.Millisecond
	// defaultDecay is how quickly a flash fades, when a binding doesn't say.
	defaultDecay = 400 * time.Millisecond
)

// New opens the drivers cfg names and returns a lights output.
func New(cfg Config, opts Options) (*Lights, error) {
	l := &Lights{cfg: cfg, preview: opts.Preview, sounds: opts.Sounds, state: map[string]*fixtureState{}, now: time.Now}
	if err := l.open(cfg); err != nil {
		return nil, err
	}
	l.startPulses()
	return l, nil
}

func (l *Lights) driverOverride() string {
	if l.preview {
		return "console"
	}
	return ""
}

// open opens cfg's drivers and, once they're all open, closes the old ones.
func (l *Lights) open(cfg Config) error {
	ds, owner, err := openDrivers(cfg.specs(l.driverOverride()))
	if err != nil {
		return err
	}
	for _, d := range l.drivers {
		_ = d.Close()
	}
	l.drivers, l.owner = ds, owner
	l.info = map[string]FixtureInfo{}
	for _, d := range ds {
		for _, fi := range d.Fixtures() {
			l.info[fi.Name] = fi
		}
	}
	return nil
}

// Reload swaps in a new config (already loaded and checked), reopening
// the drivers only if the fixtures changed. Fixtures that are still there
// keep easing from where they were.
func (l *Lights) Reload(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !reflect.DeepEqual(cfg.specs(""), l.cfg.specs("")) {
		if err := l.open(cfg); err != nil {
			return err
		}
	}
	for name := range l.state {
		if _, ok := cfg.Fixtures[name]; !ok {
			delete(l.state, name)
		}
	}
	// A changed binding should show at once, deadband or not.
	for _, st := range l.state {
		st.sent = nil
	}
	l.cfg = cfg
	l.startPulses()
	return nil
}

// SetSounds updates which input each sound follows, after a theme reload.
func (l *Lights) SetSounds(sounds map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sounds = maps.Clone(sounds)
}

// Send flashes the pulse bindings for the sound an event comes from: as
// bright as the note or sample is loud, fading with the binding's decay.
// Looping samples and controls are a sound's level, not events, so they
// don't flash anything.
func (l *Lights) Send(e event.Event) error {
	var actor string
	var intensity float64
	switch ev := e.(type) {
	case event.Note:
		actor, intensity = ev.Actor, float64(ev.Velocity)/127
	case event.Sample:
		if ev.Loop {
			return nil
		}
		actor, intensity = ev.Actor, ev.Velocity
	default:
		return nil
	}
	intensity = clamp01(intensity)

	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, b := range l.cfg.Bindings {
		if b.Mode != "pulse" || b.Sound != actor {
			continue
		}
		st := l.stateFor(b.Fixture)
		if len(st.flashes) < maxFlashes {
			st.flashes = append(st.flashes, flash{at: now.Add(l.cfg.Delay), intensity: intensity})
		}
		// Without a delay, show it at once rather than at the next draw.
		catchUp(st, b, now)
	}
	return nil
}

// catchUp takes in the flashes that are due by t, each as bright as it
// is or as what's left of the flash before, whichever is brighter.
func catchUp(st *fixtureState, b Binding, t time.Time) {
	n := 0
	for _, f := range st.flashes {
		if f.at.After(t) {
			break
		}
		st.level = math.Max(decayed(st, b, f.at), f.intensity)
		st.levelAt = f.at
		n++
	}
	st.flashes = st.flashes[n:]
}

// decayed is a pulse binding's flash level, faded to t.
func decayed(st *fixtureState, b Binding, t time.Time) float64 {
	if st.levelAt.IsZero() {
		return 0
	}
	tau := b.Decay
	if tau <= 0 {
		tau = defaultDecay
	}
	dt := math.Max(0, t.Sub(st.levelAt).Seconds())
	return st.level * math.Exp(-dt/tau.Seconds())
}

func (l *Lights) stateFor(fixture string) *fixtureState {
	st := l.state[fixture]
	if st == nil {
		st = &fixtureState{}
		l.state[fixture] = st
	}
	return st
}

// startPulses runs the pulse loop while there are pulse bindings, and
// stops it when there aren't. The caller holds l.mu, or is New.
func (l *Lights) startPulses() {
	want := false
	for _, b := range l.cfg.Bindings {
		if b.Mode == "pulse" {
			want = true
		}
	}
	running := l.stopPulses != nil
	switch {
	case want && !running && runPulseLoop:
		l.stopPulses, l.pulsesDone = make(chan struct{}), make(chan struct{})
		go l.pulseLoop(l.stopPulses, l.pulsesDone)
	case !want && running:
		close(l.stopPulses)
		l.stopPulses = nil // the loop finishes once it gets the lock
	}
}

// runPulseLoop is false in tests that draw pulses themselves.
var runPulseLoop = true

func (l *Lights) pulseLoop(stop, done chan struct{}) {
	defer close(done)
	t := time.NewTicker(pulseTick)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			l.drawPulses()
		}
	}
}

// drawPulses sends every pulse binding's current flash.
func (l *Lights) drawPulses() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	frames := map[Driver]Frame{}
	for _, b := range l.cfg.Bindings {
		if b.Mode != "pulse" {
			continue
		}
		st := l.stateFor(b.Fixture)
		catchUp(st, b, now)
		l.queue(frames, b, st, l.pixel(b, decayed(st, b, now), now), now)
	}
	l.apply(frames)
}

// OnInputs eases every bound fixture towards its channel's value and
// sends the ones that have changed perceptibly to their drivers.
func (l *Lights) OnInputs(t time.Time, in map[string]float64) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dt := 0.0
	if !l.last.IsZero() {
		dt = math.Max(0, t.Sub(l.last).Seconds())
	}
	l.last = t

	frames := map[Driver]Frame{}
	for _, b := range l.cfg.Bindings {
		if b.Mode == "pulse" {
			continue
		}
		input := b.Input
		if b.Sound != "" {
			input = l.sounds[b.Sound]
		}
		target := clamp01(in[input])

		st := l.stateFor(b.Fixture)
		if !st.started {
			// Show where things are now rather than fading up from dark.
			st.value, st.started = target, true
		} else {
			tau := b.Rise
			if target < st.value {
				tau = b.Fall
			}
			st.value = ease(st.value, target, dt, tau)
		}

		l.queue(frames, b, st, l.pixel(b, st.value, t), t)
	}
	l.apply(frames)
}

// queue adds px for b's fixture to its driver's frame, unless the change
// wouldn't show or the driver had an update too recently.
func (l *Lights) queue(frames map[Driver]Frame, b Binding, st *fixtureState, px Pixel, t time.Time) {
	info := l.info[b.Fixture]
	if st.sent != nil {
		// A clock that went backwards shouldn't hold updates up.
		since := t.Sub(st.sentAt)
		if (since >= 0 && since < info.MaxRate) || !perceptible(*st.sent, px) {
			return
		}
	}
	pixels := make([]Pixel, max(info.Pixels, 1))
	for i := range pixels {
		pixels[i] = px
	}
	d := l.owner[b.Fixture]
	f, ok := frames[d]
	if !ok {
		f = Frame{Time: t, Fixtures: map[string][]Pixel{}}
		frames[d] = f
	}
	f.Fixtures[b.Fixture] = pixels
	st.sent, st.sentAt = &px, t
}

// apply hands each driver its frame.
func (l *Lights) apply(frames map[Driver]Frame) {
	for _, d := range l.drivers {
		f, ok := frames[d]
		if !ok {
			continue
		}
		if err := d.Apply(context.Background(), f); err != nil {
			log.Printf("lights: %v", err)
		}
	}
}

// pixel is what binding b shows for value v at time t, guardrails and all.
func (l *Lights) pixel(b Binding, v float64, t time.Time) Pixel {
	var px Pixel
	if b.Palette != "" {
		px = l.cfg.Palettes[b.Palette].at(v)
	} else {
		c, _ := ParseColor(b.Color) // checked when loaded
		px = Pixel{Color: c, Brightness: v}
	}
	if m := l.cfg.Fixtures[b.Fixture].MaxBrightness; m > 0 {
		px.Brightness = math.Min(px.Brightness, m)
	}
	if q := l.cfg.Quiet; q != nil && q.covers(t) {
		px.Brightness = math.Min(px.Brightness, q.MaxBrightness)
	}
	return px
}

// at is the palette's colour and brightness for v, blended between the
// stops either side of it.
func (p Palette) at(v float64) Pixel {
	if len(p) == 0 {
		return Pixel{}
	}
	if v <= p[0].At {
		return Pixel{p[0].rgb, p[0].Brightness}
	}
	for i := 1; i < len(p); i++ {
		a, b := p[i-1], p[i]
		if v <= b.At {
			t := (v - a.At) / (b.At - a.At)
			return Pixel{
				Color:      Mix(a.rgb, b.rgb, t),
				Brightness: a.Brightness + (b.Brightness-a.Brightness)*t,
			}
		}
	}
	last := p[len(p)-1]
	return Pixel{last.rgb, last.Brightness}
}

// ease moves from towards to over dt seconds with time constant tau: about
// two thirds of the way after tau, nearly all of it after three. A tau of
// 0 jumps straight there.
func ease(from, to, dt float64, tau time.Duration) float64 {
	if tau <= 0 {
		return to
	}
	return from + (to-from)*(1-math.Exp(-dt/tau.Seconds()))
}

// perceptible reports whether going from a to b would visibly change a
// light. Colour hardly shows on a light that's (nearly) off.
func perceptible(a, b Pixel) bool {
	if math.Abs(a.Brightness-b.Brightness) >= brightnessDeadband {
		return true
	}
	if a.Brightness < brightnessDeadband && b.Brightness < brightnessDeadband {
		return false
	}
	return distance(a.Color, b.Color) >= colorDeadband
}

// Close turns nothing off (a light keeps its last colour), but closes the
// drivers.
func (l *Lights) Close() error {
	l.mu.Lock()
	if l.stopPulses != nil {
		close(l.stopPulses)
		l.stopPulses = nil
		done := l.pulsesDone
		l.mu.Unlock()
		<-done
		l.mu.Lock()
	}
	defer l.mu.Unlock()
	var first error
	for _, d := range l.drivers {
		if err := d.Close(); err != nil && first == nil {
			first = err
		}
	}
	l.drivers = nil
	return first
}
