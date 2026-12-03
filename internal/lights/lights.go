// Package lights drives coloured lights from the same telemetry that
// drives the soundscape. A lights file (see Config) binds each fixture to
// a channel, a theme input or the input a sound follows, and a palette;
// the engine eases each fixture towards its palette colour and hands
// frames to drivers, which know about Hue bulbs, LED strips or a
// terminal. The engine knows about none of them.
package lights

import (
	"context"
	"fmt"
	"log"
	"maps"
	"math"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/clock"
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
	// Clock is the run's: the wall clock (nil means it too), or a render's
	// virtual one, which pulses are then drawn on.
	Clock clock.Clock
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

	fixtures map[string]*fixtureState // by fixture name
	bindings map[string]*bindingState // by bindingKey
	last     time.Time

	// now is the time pulses are drawn at: the run's clock's.
	now func() time.Time
	// virtual is the render's clock, for a run faster than real time,
	// which pulses are drawn on instead of the wall clock; nil otherwise.
	virtual clock.Clock
	// stopPulses ends the pulse loop, when one is running.
	stopPulses chan struct{}
	pulsesDone chan struct{}
	// pulseRun counts the pulse loops started on a virtual clock; a loop
	// stops when it's no longer the latest, or stopPulses is nil.
	pulseRun int
}

// fixtureState is what a fixture shows: every segment, as its bindings
// last drew them, and what was last sent.
type fixtureState struct {
	pixels []Pixel
	sent   []Pixel // nil until something's sent
	sentAt time.Time
}

// bindingState is what a binding remembers between draws.
type bindingState struct {
	value   float64 // the eased value, for a binding to an input
	started bool
	held    float64 // the palette threshold hysteresis is holding, if any
	flashes []flash // a pulse binding's recent and pending flashes
}

// bindingKey identifies a binding across reloads: its fixture and
// segments, which no other binding shares.
func bindingKey(b Binding) string {
	return fmt.Sprint(b.Fixture, b.Segments)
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
	l := &Lights{cfg: cfg, preview: opts.Preview, sounds: opts.Sounds,
		fixtures: map[string]*fixtureState{}, bindings: map[string]*bindingState{}, now: time.Now}
	if c := opts.Clock; c != nil {
		if _, wall := c.(clock.Real); !wall {
			l.now, l.virtual = c.Now, c
		}
	}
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

// open opens cfg's drivers and, once they're all open and cfg's segments
// check out against them, closes the old ones.
func (l *Lights) open(cfg Config) error {
	ds, owner, err := openDrivers(cfg.specs(l.driverOverride()))
	if err != nil {
		return err
	}
	info := map[string]FixtureInfo{}
	for _, d := range ds {
		for _, fi := range d.Fixtures() {
			info[fi.Name] = fi
		}
	}
	if err := checkSegments(cfg, info); err != nil {
		for _, d := range ds {
			_ = d.Close()
		}
		return err
	}
	for _, d := range l.drivers {
		_ = d.Close()
	}
	l.drivers, l.owner, l.info = ds, owner, info
	return nil
}

// checkSegments checks that every binding's segments are among its
// fixture's, which only the driver may know.
func checkSegments(cfg Config, info map[string]FixtureInfo) error {
	var issues []error
	for i, b := range cfg.Bindings {
		n := pixelsIn(cfg, info, b.Fixture)
		for _, s := range b.Segments {
			if s > n {
				issues = append(issues, fmt.Errorf("binding %d (%s): segment %d, but %s has %d", i+1, b.Fixture, s, b.Fixture, n))
			}
		}
	}
	if len(issues) > 0 {
		return joinIssues(issues)
	}
	return nil
}

// pixelsIn is how many segments cfg draws a fixture in: as many as the
// file says, or else as its driver has.
func pixelsIn(cfg Config, info map[string]FixtureInfo, fixture string) int {
	if n := cfg.Fixtures[fixture].Pixels; n > 0 {
		return n
	}
	return max(info[fixture].Pixels, 1)
}

// Reload swaps in a new config (already loaded and checked), reopening
// the drivers only if the fixtures changed. Bindings that are still there
// keep easing from where they were.
func (l *Lights) Reload(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !reflect.DeepEqual(cfg.specs(""), l.cfg.specs("")) {
		if err := l.open(cfg); err != nil {
			return err
		}
	} else if err := checkSegments(cfg, l.info); err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, b := range cfg.Bindings {
		keep[bindingKey(b)] = true
	}
	for k := range l.bindings {
		if !keep[k] {
			delete(l.bindings, k)
		}
	}
	// A fixture starts again from dark, and a changed binding should show
	// at once, deadband or not.
	l.fixtures = map[string]*fixtureState{}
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
		if !b.pulse() || b.Sound != actor {
			continue
		}
		bs := l.bindingFor(b)
		if len(bs.flashes) < maxFlashes {
			bs.flashes = append(bs.flashes, flash{at: now.Add(l.cfg.Delay), intensity: intensity})
		}
	}
	return nil
}

func decayOf(b Binding) time.Duration {
	if b.Decay <= 0 {
		return defaultDecay
	}
	return b.Decay
}

// level is a pulse binding's flash at t: the brightest of its flashes
// shown by then, each fading from when it was shown, so a quiet flash
// doesn't cut a loud one short.
func (bs *bindingState) level(b Binding, t time.Time) float64 {
	tau := decayOf(b).Seconds()
	v := 0.0
	for _, f := range bs.flashes {
		if f.at.After(t) {
			break
		}
		v = math.Max(v, f.intensity*math.Exp(-t.Sub(f.at).Seconds()/tau))
	}
	return v
}

// forget drops the flashes that have faded out everywhere by now, the
// last segment of a climb included.
func (bs *bindingState) forget(b Binding, now time.Time) {
	gone := now.Add(-b.Climb - 10*decayOf(b))
	n := 0
	for n < len(bs.flashes) && bs.flashes[n].at.Before(gone) {
		n++
	}
	bs.flashes = bs.flashes[n:]
}

func (l *Lights) bindingFor(b Binding) *bindingState {
	k := bindingKey(b)
	bs := l.bindings[k]
	if bs == nil {
		bs = &bindingState{held: math.Inf(-1)}
		l.bindings[k] = bs
	}
	return bs
}

// fixtureFor is a fixture's state, its segments all dark to begin with.
func (l *Lights) fixtureFor(name string) *fixtureState {
	st := l.fixtures[name]
	if st == nil {
		st = &fixtureState{pixels: make([]Pixel, pixelsIn(l.cfg, l.info, name))}
		l.fixtures[name] = st
	}
	return st
}

// segments are the fixture's pixels a binding draws, counting from 0.
func (l *Lights) segments(b Binding) []int {
	if len(b.Segments) > 0 {
		out := make([]int, len(b.Segments))
		for i, s := range b.Segments {
			out[i] = s - 1
		}
		return out
	}
	out := make([]int, pixelsIn(l.cfg, l.info, b.Fixture))
	for i := range out {
		out[i] = i
	}
	return out
}

// startPulses runs the pulse loop while there are pulse bindings, and
// stops it when there aren't. The caller holds l.mu, or is New.
func (l *Lights) startPulses() {
	want := false
	for _, b := range l.cfg.Bindings {
		if b.pulse() {
			want = true
		}
	}
	running := l.stopPulses != nil
	switch {
	case want && !running && runPulseLoop:
		l.stopPulses, l.pulsesDone = make(chan struct{}), make(chan struct{})
		if l.virtual != nil {
			// Nothing to wait for on a virtual clock: the render runs
			// each draw as it reaches its time.
			close(l.pulsesDone)
			l.pulseRun++
			l.virtualPulses(l.pulseRun)
			return
		}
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

// virtualPulses draws pulses every pulseTick of a render's virtual clock,
// until the loop it's part of, run, is stopped. The caller holds l.mu.
func (l *Lights) virtualPulses(run int) {
	l.virtual.AfterFunc(pulseTick, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if run != l.pulseRun || l.stopPulses == nil {
			return
		}
		l.drawPulsesLocked()
		l.virtualPulses(run)
	})
}

// drawPulses sends every pulse binding's current flash.
func (l *Lights) drawPulses() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drawPulsesLocked()
}

func (l *Lights) drawPulsesLocked() {
	now := l.now()
	drawn := map[string]bool{}
	for _, b := range l.cfg.Bindings {
		if !b.pulse() {
			continue
		}
		bs := l.bindingFor(b)
		bs.forget(b, now)
		segs := l.segments(b)
		px := make([]Pixel, len(segs))
		for i := range segs {
			// With a climb, each segment sees the flashes a little later
			// than the one below it.
			t := now
			if len(segs) > 1 {
				t = now.Add(-time.Duration(float64(b.Climb) * float64(i) / float64(len(segs)-1)))
			}
			px[i] = l.pixel(b, l.colour(b, bs.level(b, t)), now)
		}
		l.draw(b, segs, px)
		drawn[b.Fixture] = true
	}
	l.send(drawn, now)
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

	drawn := map[string]bool{}
	for _, b := range l.cfg.Bindings {
		if b.pulse() {
			continue
		}
		input := b.Input
		if b.Sound != "" {
			input = l.sounds[b.Sound]
		}
		target := clamp01(in[input])

		bs := l.bindingFor(b)
		if !bs.started {
			// Show where things are now rather than fading up from dark.
			bs.value, bs.started = target, true
		} else {
			tau := b.Rise
			if target < bs.value {
				tau = b.Fall
			}
			bs.value = ease(bs.value, target, dt, tau)
		}

		segs := l.segments(b)
		l.draw(b, segs, l.ambient(b, bs, len(segs), t))
		drawn[b.Fixture] = true
	}
	l.send(drawn, t)
}

// ambient is what a binding to an input shows on its n segments, for its
// eased value.
func (l *Lights) ambient(b Binding, bs *bindingState, n int, t time.Time) []Pixel {
	v := bs.value
	px := make([]Pixel, n)
	switch b.Mode {
	case "meter":
		// Each segment lights as the value passes through its share of
		// the range, in the colour for its middle.
		for i := range px {
			c := l.colour(b, (float64(i)+0.5)/float64(n))
			if b.Palette == "" {
				c.Brightness = 1
			}
			c.Brightness *= clamp01(v*float64(n) - float64(i))
			px[i] = l.pixel(b, c, t)
		}
	case "spread":
		for i := range px {
			pos := (float64(i)+0.5)/float64(n) - 0.5
			px[i] = l.pixel(b, l.colour(b, v+pos*b.width()), t)
		}
	default:
		if b.Palette != "" {
			v = l.cfg.Palettes[b.Palette].hold(v, &bs.held, b.hysteresis())
		}
		c := l.pixel(b, l.colour(b, v), t)
		for i := range px {
			px[i] = c
		}
	}
	return px
}

// draw puts a binding's pixels on its segments of the fixture.
func (l *Lights) draw(b Binding, segs []int, px []Pixel) {
	st := l.fixtureFor(b.Fixture)
	for i, s := range segs {
		if s < len(st.pixels) {
			st.pixels[s] = px[i]
		}
	}
}

// send hands the drawn fixtures to their drivers, those whose change
// would show and whose driver can take an update so soon.
func (l *Lights) send(drawn map[string]bool, t time.Time) {
	frames := map[Driver]Frame{}
	for _, name := range sortedKeys(drawn) {
		st := l.fixtureFor(name)
		info := l.info[name]
		if st.sent != nil {
			// A clock that went backwards shouldn't hold updates up.
			since := t.Sub(st.sentAt)
			if (since >= 0 && since < info.MaxRate) || !anyPerceptible(st.sent, st.pixels) {
				continue
			}
		}
		d := l.owner[name]
		f, ok := frames[d]
		if !ok {
			f = Frame{Time: t, Fixtures: map[string][]Pixel{}}
			frames[d] = f
		}
		f.Fixtures[name] = l.forDriver(name, st.pixels)
		st.sent, st.sentAt = slices.Clone(st.pixels), t
	}
	l.apply(frames)
}

// forDriver turns a fixture's segments into its driver's pixels: the other
// way up if it's reversed (not in a preview, which shows them in order),
// and stretched or squeezed to as many pixels as the driver has.
func (l *Lights) forDriver(name string, segs []Pixel) []Pixel {
	src := slices.Clone(segs)
	if l.cfg.Fixtures[name].Reverse && !l.preview {
		slices.Reverse(src)
	}
	n := max(l.info[name].Pixels, 1)
	if n == len(src) {
		return src
	}
	out := make([]Pixel, n)
	for j := range out {
		out[j] = src[(2*j+1)*len(src)/(2*n)]
	}
	return out
}

// anyPerceptible reports whether any segment would visibly change.
func anyPerceptible(a, b []Pixel) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if perceptible(a[i], b[i]) {
			return true
		}
	}
	return false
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

// colour is binding b's colour and brightness for value v: its palette's,
// or its colour at brightness v.
func (l *Lights) colour(b Binding, v float64) Pixel {
	if b.Palette != "" {
		return l.cfg.Palettes[b.Palette].at(v)
	}
	c, _ := ParseColor(b.Color) // checked when loaded
	return Pixel{Color: c, Brightness: clamp01(v)}
}

// pixel is px with the guardrails on: the fixture's brightness cap, and
// quiet hours at time t.
func (l *Lights) pixel(b Binding, px Pixel, t time.Time) Pixel {
	if m := l.cfg.Fixtures[b.Fixture].MaxBrightness; m > 0 {
		px.Brightness = math.Min(px.Brightness, m)
	}
	if q := l.cfg.Quiet; q != nil && q.covers(t) {
		px.Brightness = math.Min(px.Brightness, q.MaxBrightness)
	}
	return px
}

// at is the palette's colour and brightness for v: blended between the
// stops either side of it, or, below a threshold (a stop with From), the
// stop before's.
func (p Palette) at(v float64) Pixel {
	if len(p) == 0 {
		return Pixel{}
	}
	if v <= p[0].pos {
		return Pixel{p[0].rgb, p[0].bright}
	}
	for i := 1; i < len(p); i++ {
		a, b := p[i-1], p[i]
		if v >= b.pos {
			continue
		}
		if b.jump {
			return Pixel{a.rgb, a.bright}
		}
		t := (v - a.pos) / (b.pos - a.pos)
		return Pixel{
			Color:      Mix(a.rgb, b.rgb, t),
			Brightness: a.bright + (b.bright-a.bright)*t,
		}
	}
	last := p[len(p)-1]
	return Pixel{last.rgb, last.bright}
}

// threshold is the highest threshold at or below v, or -Inf.
func (p Palette) threshold(v float64) float64 {
	t := math.Inf(-1)
	for _, s := range p {
		if s.jump && s.pos <= v {
			t = s.pos
		}
	}
	return t
}

// hold is the value to show v as, keeping the colour past a threshold the
// value has crossed until it falls h below it: held is the threshold
// being held, kept between calls.
func (p Palette) hold(v float64, held *float64, h float64) float64 {
	t := p.threshold(v)
	if t >= *held || v < *held-h {
		*held = t
		return v
	}
	return *held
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
