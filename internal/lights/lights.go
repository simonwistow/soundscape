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
}

type fixtureState struct {
	value   float64 // the binding's eased value
	started bool
	sent    *Pixel // the last pixel sent, if any
	sentAt  time.Time
}

// New opens the drivers cfg names and returns a lights output.
func New(cfg Config, opts Options) (*Lights, error) {
	l := &Lights{cfg: cfg, preview: opts.Preview, sounds: opts.Sounds, state: map[string]*fixtureState{}}
	if err := l.open(cfg); err != nil {
		return nil, err
	}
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
	return nil
}

// SetSounds updates which input each sound follows, after a theme reload.
func (l *Lights) SetSounds(sounds map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sounds = maps.Clone(sounds)
}

// Send takes the theme's events. Ambient lights only need inputs, so for
// now it ignores them; pulse mode will use them.
func (l *Lights) Send(event.Event) error { return nil }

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
		input := b.Input
		if b.Sound != "" {
			input = l.sounds[b.Sound]
		}
		target := clamp01(in[input])

		st := l.state[b.Fixture]
		if st == nil {
			st = &fixtureState{}
			l.state[b.Fixture] = st
		}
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

		px := l.pixel(b, st.value, t)
		info := l.info[b.Fixture]
		if st.sent != nil {
			// A clock that went backwards shouldn't hold updates up.
			since := t.Sub(st.sentAt)
			if (since >= 0 && since < info.MaxRate) || !perceptible(*st.sent, px) {
				continue
			}
		}

		n := max(info.Pixels, 1)
		pixels := make([]Pixel, n)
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
