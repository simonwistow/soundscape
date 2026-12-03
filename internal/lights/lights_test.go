package lights

import (
	"bytes"
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/event"
)

// fakeDriver records the frames it's given. The "fake" driver hands out
// the latest one it opened in lastFake.
type fakeDriver struct {
	fixtures []FixtureInfo
	frames   []Frame
	closed   bool
}

var (
	lastFake    *fakeDriver
	fakeMaxRate time.Duration
)

func init() {
	Register("fake", func(specs []FixtureSpec) (Driver, error) {
		d := &fakeDriver{}
		for _, s := range specs {
			// channels: N gives a fixture N pixels, as a light with
			// several channels has.
			n, _ := strconv.Atoi(s.Options["channels"])
			d.fixtures = append(d.fixtures, FixtureInfo{Name: s.Name, Pixels: max(n, 1), MaxRate: fakeMaxRate})
		}
		lastFake = d
		return d, nil
	})
}

func (d *fakeDriver) Fixtures() []FixtureInfo { return d.fixtures }
func (d *fakeDriver) Apply(_ context.Context, f Frame) error {
	d.frames = append(d.frames, f)
	return nil
}
func (d *fakeDriver) Close() error { d.closed = true; return nil }

// last returns the most recent pixel sent for fixture, failing if none was.
func (d *fakeDriver) last(t *testing.T, fixture string) Pixel {
	t.Helper()
	return d.lastAll(t, fixture)[0]
}

// lastAll returns the most recent pixels sent for fixture.
func (d *fakeDriver) lastAll(t *testing.T, fixture string) []Pixel {
	t.Helper()
	for i := len(d.frames) - 1; i >= 0; i-- {
		if px, ok := d.frames[i].Fixtures[fixture]; ok {
			return px
		}
	}
	t.Fatalf("nothing sent for %s", fixture)
	return nil
}

const healthYAML = `
fixtures:
  lamp: { driver: fake, light: "Study Hue Lamp" }
palettes:
  health:
    - { at: 0.0, color: "#2ecc40", brightness: 0.25 }
    - { at: 0.5, color: "#ff4136", brightness: 0.25 }
    - { at: 1.0, color: "#ff4136", brightness: 1.0 }
bindings:
  - { fixture: lamp, input: trouble, palette: health, rise: 60s, fall: 5m }
`

func load(t *testing.T, yaml string) Config {
	t.Helper()
	c, err := Load(fstest.MapFS{"l.yaml": {Data: []byte(yaml)}}, "l.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func loadErr(yaml string) error {
	_, err := Load(fstest.MapFS{"l.yaml": {Data: []byte(yaml)}}, "l.yaml")
	return err
}

func newLights(t *testing.T, yaml string, opts Options) (*Lights, *fakeDriver) {
	t.Helper()
	lastFake = nil
	l, err := New(load(t, yaml), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, lastFake
}

func at(s int) time.Time {
	return time.Date(2026, 11, 29, 12, 0, 0, 0, time.Local).Add(time.Duration(s) * time.Second)
}

func TestParseColor(t *testing.T) {
	c, err := ParseColor("#ff4136")
	if err != nil || c.Hex() != "#ff4136" {
		t.Errorf("ParseColor(#ff4136) = %v (%s), %v", c, c.Hex(), err)
	}
	for _, bad := range []string{"red", "#ff41", "#gg4136", ""} {
		if _, err := ParseColor(bad); err == nil {
			t.Errorf("ParseColor(%q) accepted", bad)
		}
	}
}

func TestMixEndsAtItsColours(t *testing.T) {
	g, _ := ParseColor("#2ecc40")
	r, _ := ParseColor("#ff4136")
	if got := Mix(g, r, 0).Hex(); got != "#2ecc40" {
		t.Errorf("Mix at 0 = %s", got)
	}
	if got := Mix(g, r, 1).Hex(); got != "#ff4136" {
		t.Errorf("Mix at 1 = %s", got)
	}
}

// Green to red should pass through a bright yellow-orange, not the dim
// brown a straight RGB fade gives.
func TestMixGreenToRedAvoidsMud(t *testing.T) {
	g, _ := ParseColor("#2ecc40")
	r, _ := ParseColor("#ff4136")
	mid := Mix(g, r, 0.5)
	rgbMid := RGB{(g.R + r.R) / 2, (g.G + r.G) / 2, (g.B + r.B) / 2}

	if mid.R < 0.7 || mid.G < 0.5 || mid.B > 0.3 {
		t.Errorf("midpoint %s isn't a yellow-orange", mid.Hex())
	}
	chroma := func(c RGB) float64 { return c.lab().lch().C }
	if chroma(mid) <= chroma(rgbMid) {
		t.Errorf("midpoint %s (chroma %.3f) is no more colourful than RGB's %s (%.3f)",
			mid.Hex(), chroma(mid), rgbMid.Hex(), chroma(rgbMid))
	}
	lightness := func(c RGB) float64 { return c.lab().L }
	if lightness(mid) < math.Min(lightness(g), lightness(r)) {
		t.Errorf("midpoint %s is darker than both ends", mid.Hex())
	}
}

func TestPaletteAt(t *testing.T) {
	p := load(t, healthYAML).Palettes["health"]
	cases := []struct {
		v          float64
		hex        string
		brightness float64
	}{
		{-1, "#2ecc40", 0.25},
		{0, "#2ecc40", 0.25},
		{0.5, "#ff4136", 0.25},
		{0.75, "#ff4136", 0.625},
		{1, "#ff4136", 1},
		{2, "#ff4136", 1},
	}
	for _, c := range cases {
		px := p.at(c.v)
		if px.Color.Hex() != c.hex || math.Abs(px.Brightness-c.brightness) > 1e-9 {
			t.Errorf("at(%v) = %s %.3f, want %s %.3f", c.v, px.Color.Hex(), px.Brightness, c.hex, c.brightness)
		}
	}
}

func TestEase(t *testing.T) {
	if got := ease(0, 1, 60, time.Minute); math.Abs(got-(1-math.Exp(-1))) > 1e-9 {
		t.Errorf("one time constant got to %v, want about 0.63", got)
	}
	if got := ease(0.2, 1, 5, 0); got != 1 {
		t.Errorf("no time constant got to %v, want 1", got)
	}
}

func TestLoadReadsDurationsAndOptions(t *testing.T) {
	c := load(t, healthYAML)
	b := c.Bindings[0]
	if b.Rise != time.Minute || b.Fall != 5*time.Minute {
		t.Errorf("rise, fall = %v, %v; want 1m0s, 5m0s", b.Rise, b.Fall)
	}
	if got := c.Fixtures["lamp"].Options["light"]; got != "Study Hue Lamp" {
		t.Errorf("light option = %q", got)
	}
}

func TestLoadRejects(t *testing.T) {
	base := `
fixtures:
  lamp: { driver: fake }
palettes:
  p: [ { at: 0, color: "#000000", brightness: 0 }, { at: 1, color: "#ffffff", brightness: 1 } ]
`
	cases := map[string]struct{ yaml, want string }{
		"unknown key":        {base + "binding: []\n", "field binding not found"},
		"unknown fixture":    {base + "bindings: [ { fixture: desk, input: trouble, color: \"#ffffff\" } ]\n", `no fixture "desk"`},
		"pulse on an input":  {base + "bindings: [ { fixture: lamp, input: trouble, mode: pulse, color: \"#ffffff\" } ]\n", "needs a sound"},
		"two bindings":       {base + "bindings: [ { fixture: lamp, input: a, palette: p }, { fixture: lamp, input: b, palette: p } ]\n", "already driven by binding 1"},
		"input and sound":    {base + "bindings: [ { fixture: lamp, input: a, sound: b, palette: p } ]\n", "not both or neither"},
		"no colour":          {base + "bindings: [ { fixture: lamp, input: a } ]\n", "give a palette or a color"},
		"unknown palette":    {base + "bindings: [ { fixture: lamp, input: a, palette: q } ]\n", `no palette "q"`},
		"bad colour":         {base + "bindings: [ { fixture: lamp, input: a, color: red } ]\n", "want #rrggbb"},
		"stops out of order": {"fixtures: { lamp: { driver: fake } }\npalettes: { p: [ { at: 0.5, color: \"#000000\" }, { at: 0.2, color: \"#ffffff\" } ] }\n", "should be after the stop before"},
		"bad quiet time":     {base + "quiet: { from: \"late\", to: \"07:00\", max_brightness: 0.1 }\n", "quiet: from"},
		"no driver":          {"fixtures: { lamp: { light: x } }\n", "no driver"},
		"brightness cap":     {"fixtures: { lamp: { driver: fake, max_brightness: 2 } }\n", "max_brightness 2"},
	}
	for name, c := range cases {
		err := loadErr(c.yaml)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, c.want)
		}
	}
}

func TestCheckAgainstTheme(t *testing.T) {
	c := load(t, `
fixtures: { a: { driver: fake }, b: { driver: fake }, c: { driver: fake } }
bindings:
  - { fixture: a, input: trouble, color: "#ffffff" }
  - { fixture: b, input: storm, color: "#ffffff" }
  - { fixture: c, sound: owls, color: "#ffffff" }
`)
	issues := c.Check(Channels{Inputs: []string{"trouble", "activity"}, Sounds: map[string]string{"birds": "activity"}})
	if len(issues) != 2 {
		t.Fatalf("issues = %v, want two", issues)
	}
	if !strings.Contains(issues[0].Error(), `no input "storm"`) || !strings.Contains(issues[1].Error(), `no sound "owls"`) {
		t.Errorf("issues = %v", issues)
	}
}

// The phase 1 goal: trouble going up turns the lamp from green to red,
// and then brighter, gradually.
func TestTroubleDriftsGreenToRedThenBrighter(t *testing.T) {
	l, d := newLights(t, healthYAML, Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 0})
	if px := d.last(t, "lamp"); px.Color.Hex() != "#2ecc40" || px.Brightness != 0.25 {
		t.Fatalf("starts at %s %.2f, want the green at 25%%", px.Color.Hex(), px.Brightness)
	}

	red, _ := ParseColor("#ff4136")
	var dist, bright []float64
	for s := 1; s <= 300; s++ {
		l.OnInputs(at(s), map[string]float64{"trouble": 1})
		px := d.last(t, "lamp")
		dist = append(dist, distance(px.Color, red))
		bright = append(bright, px.Brightness)
	}
	// After 10 s (a sixth of the rise) it's still mostly green.
	if dist[9] < 0.1 {
		t.Errorf("after 10s it's already nearly red (distance %.3f)", dist[9])
	}
	for i := 1; i < len(dist); i++ {
		if dist[i] > dist[i-1]+1e-9 || bright[i] < bright[i-1]-1e-9 {
			t.Fatalf("at %ds it moved away from red or dimmed", i+1)
		}
	}
	// It's red before it brightens: when brightness first rises above
	// 25%, the colour has reached red.
	for i, b := range bright {
		if b > 0.26 {
			if dist[i] > 1e-6 {
				t.Errorf("brightening at %ds while still %.3f from red", i+1, dist[i])
			}
			break
		}
	}
	if bright[len(bright)-1] < 0.9 {
		t.Errorf("after 5 minutes (five rises) brightness is %.2f, want nearly 1", bright[len(bright)-1])
	}
}

func TestFallIsSlowerThanRise(t *testing.T) {
	l, d := newLights(t, `
fixtures: { lamp: { driver: fake } }
bindings: [ { fixture: lamp, input: trouble, color: "#ffffff", rise: 10s, fall: 100s } ]
`, Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 0})
	l.OnInputs(at(10), map[string]float64{"trouble": 1})
	up := d.last(t, "lamp").Brightness
	l.OnInputs(at(20), map[string]float64{"trouble": 0})
	down := up - d.last(t, "lamp").Brightness
	if up < 0.6 || down > 0.1 {
		t.Errorf("rose %.2f in one rise but fell %.2f in the same time; want quick up, slow down", up, down)
	}
}

func TestDeadbandSkipsInvisibleChanges(t *testing.T) {
	l, d := newLights(t, healthYAML, Options{})
	for s := 0; s < 10; s++ {
		l.OnInputs(at(s), map[string]float64{"trouble": 0.3 + 0.0001*float64(s)})
	}
	if len(d.frames) != 1 {
		t.Errorf("sent %d frames for a steady input, want 1", len(d.frames))
	}
}

func TestMaxRateHoldsUpdatesBack(t *testing.T) {
	fakeMaxRate = 5 * time.Second
	defer func() { fakeMaxRate = 0 }()
	l, d := newLights(t, `
fixtures: { lamp: { driver: fake } }
bindings: [ { fixture: lamp, input: trouble, color: "#ffffff" } ]
`, Options{})
	for s := 0; s < 10; s++ {
		l.OnInputs(at(s), map[string]float64{"trouble": float64(s) / 10})
	}
	if len(d.frames) != 2 {
		t.Errorf("sent %d frames in 10s at most every 5s, want 2", len(d.frames))
	}
}

func TestBrightnessGuardrails(t *testing.T) {
	l, d := newLights(t, `
fixtures: { lamp: { driver: fake, max_brightness: 0.6 } }
bindings: [ { fixture: lamp, input: trouble, color: "#ffffff" } ]
quiet: { from: "23:00", to: "07:00", max_brightness: 0.1 }
`, Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 1}) // noon
	if b := d.last(t, "lamp").Brightness; b != 0.6 {
		t.Errorf("at noon brightness = %v, want the fixture's cap 0.6", b)
	}
	night := time.Date(2026, 11, 30, 3, 0, 0, 0, time.Local)
	l.OnInputs(night, map[string]float64{"trouble": 1})
	if b := d.last(t, "lamp").Brightness; b != 0.1 {
		t.Errorf("at 3am brightness = %v, want quiet hours' 0.1", b)
	}
}

func TestMaxRateSurvivesTheClockGoingBack(t *testing.T) {
	fakeMaxRate = 5 * time.Second
	defer func() { fakeMaxRate = 0 }()
	l, d := newLights(t, `
fixtures: { lamp: { driver: fake } }
bindings: [ { fixture: lamp, input: trouble, color: "#ffffff" } ]
`, Options{})
	l.OnInputs(at(100), map[string]float64{"trouble": 0})
	l.OnInputs(at(0), map[string]float64{"trouble": 1})
	if b := d.last(t, "lamp").Brightness; b != 1 {
		t.Errorf("after the clock went back, brightness = %v, want the update sent", b)
	}
}

func TestSoundBindingFollowsTheSoundsInput(t *testing.T) {
	l, d := newLights(t, `
fixtures: { lamp: { driver: fake } }
bindings: [ { fixture: lamp, sound: birds, color: "#ffffff" } ]
`, Options{Sounds: map[string]string{"birds": "activity"}})
	l.OnInputs(at(0), map[string]float64{"activity": 0.7})
	if b := d.last(t, "lamp").Brightness; math.Abs(b-0.7) > 1e-9 {
		t.Errorf("brightness = %v, want activity's 0.7", b)
	}
	l.SetSounds(map[string]string{"birds": "flow"})
	l.OnInputs(at(1), map[string]float64{"activity": 0.7, "flow": 0.2})
	if b := d.last(t, "lamp").Brightness; math.Abs(b-0.2) > 1e-9 {
		t.Errorf("after the theme changed, brightness = %v, want flow's 0.2", b)
	}
}

func TestReloadKeepsDriversAndEasing(t *testing.T) {
	l, d := newLights(t, healthYAML, Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 0})
	l.OnInputs(at(60), map[string]float64{"trouble": 1})
	before := d.last(t, "lamp")

	// Same fixtures, slower rise: the same driver, carrying on from where
	// it was rather than snapping.
	if err := l.Reload(load(t, strings.Replace(healthYAML, "rise: 60s", "rise: 120s", 1))); err != nil {
		t.Fatal(err)
	}
	if d.closed || lastFake != d {
		t.Fatal("reload reopened the driver though the fixtures didn't change")
	}
	l.OnInputs(at(61), map[string]float64{"trouble": 1})
	after := d.last(t, "lamp")
	red, _ := ParseColor("#ff4136")
	if distance(after.Color, red) > distance(before.Color, red) || after.Brightness < before.Brightness || after.Brightness > before.Brightness+0.05 {
		t.Errorf("after reload went from %s %.2f to %s %.2f; want a small step on", before.Color.Hex(), before.Brightness, after.Color.Hex(), after.Brightness)
	}

}

func TestReloadReopensDriversForNewFixtures(t *testing.T) {
	l, d := newLights(t, healthYAML, Options{})
	more := strings.Replace(healthYAML, "fixtures:\n", "fixtures:\n  shelf: { driver: fake }\n", 1)
	if err := l.Reload(load(t, more)); err != nil {
		t.Fatal(err)
	}
	if !d.closed || lastFake == d {
		t.Error("reload kept the old driver though a fixture was added")
	}
}

func TestPreviewUsesTheConsole(t *testing.T) {
	var buf bytes.Buffer
	old := consoleOut
	consoleOut = &buf
	defer func() { consoleOut = old }()
	l, d := newLights(t, strings.Replace(healthYAML, "driver: fake", "driver: hue", 1), Options{Preview: true})
	if d != nil {
		t.Fatal("preview opened the fixture's own driver")
	}
	l.OnInputs(at(0), map[string]float64{"trouble": 0.5})
	out := buf.String()
	if !strings.Contains(out, "lights 12:00:00") || !strings.Contains(out, "*lamp") ||
		!strings.Contains(out, "#ff4136") || !strings.Contains(out, " 25%") {
		t.Errorf("console printed %q", out)
	}
}

func TestUnknownDriver(t *testing.T) {
	_, err := New(load(t, strings.Replace(healthYAML, "driver: fake", "driver: hue", 1)), Options{})
	if err == nil || !strings.Contains(err.Error(), `no "hue" driver`) {
		t.Errorf("err = %v", err)
	}
}

const pulseYAML = `
fixtures: { lamp: { driver: fake } }
bindings: [ { fixture: lamp, sound: birds, mode: pulse, color: "#ffffff", decay: 400ms } ]
`

// pulseLights is a lights output with pulse bindings, drawn by hand on a
// clock the test moves.
func pulseLights(t *testing.T, yaml string) (*Lights, *fakeDriver, *time.Time) {
	t.Helper()
	runPulseLoop = false
	t.Cleanup(func() { runPulseLoop = true })
	l, d := newLights(t, yaml, Options{})
	now := at(0)
	l.now = func() time.Time { return now }
	return l, d, &now
}

func TestPulseFlashesAndDecays(t *testing.T) {
	l, d, now := pulseLights(t, pulseYAML)
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; b != 0 {
		t.Fatalf("before any event brightness = %v, want 0", b)
	}
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 0.8})
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; math.Abs(b-0.8) > 1e-9 {
		t.Errorf("on the event brightness = %v, want its velocity 0.8", b)
	}
	*now = now.Add(400 * time.Millisecond)
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; math.Abs(b-0.8*math.Exp(-1)) > 1e-6 {
		t.Errorf("one decay later brightness = %v, want %v", b, 0.8*math.Exp(-1))
	}
	*now = now.Add(3 * time.Second)
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; b > 0.01 {
		t.Errorf("long after, brightness = %v, want it faded out", b)
	}
}

func TestPulseIgnoresOtherEvents(t *testing.T) {
	l, d, _ := pulseLights(t, pulseYAML)
	_ = l.Send(event.Sample{Actor: "river", Velocity: 1})
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 1, Loop: true})
	_ = l.Send(event.Control{Actor: "birds", Value: 1})
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; b != 0 {
		t.Errorf("brightness = %v after another sound, a loop and a control; want 0", b)
	}
	_ = l.Send(event.Note{Actor: "birds", Velocity: 127})
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; b != 1 {
		t.Errorf("after a full-velocity note brightness = %v, want 1", b)
	}
}

func TestPulseTakesTheBrighterFlash(t *testing.T) {
	l, d, now := pulseLights(t, pulseYAML)
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 1})
	*now = now.Add(100 * time.Millisecond)
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 0.1})
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; b < 0.7 {
		t.Errorf("a quiet event cut a loud one's flash short: brightness %v", b)
	}
}

func TestPulseAndAmbientTogether(t *testing.T) {
	l, d, _ := pulseLights(t, `
fixtures: { lamp: { driver: fake }, shelf: { driver: fake } }
bindings:
  - { fixture: lamp, input: trouble, color: "#ff0000" }
  - { fixture: shelf, sound: birds, mode: pulse, color: "#ffffff" }
`)
	l.OnInputs(at(0), map[string]float64{"trouble": 0.5})
	if _, ok := d.frames[len(d.frames)-1].Fixtures["shelf"]; ok {
		t.Error("an input tick drew the pulse fixture")
	}
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 1})
	l.drawPulses()
	f := d.frames[len(d.frames)-1]
	if _, ok := f.Fixtures["lamp"]; ok {
		t.Error("drawing pulses redrew the ambient fixture")
	}
	if f.Fixtures["shelf"][0].Brightness != 1 {
		t.Errorf("shelf = %v, want a full flash", f.Fixtures["shelf"])
	}
}

func TestPulseLoopRunsOnlyWithPulseBindings(t *testing.T) {
	l, _ := newLights(t, healthYAML, Options{})
	if l.stopPulses != nil {
		t.Error("a pulse loop runs with no pulse bindings")
	}
	if err := l.Reload(load(t, pulseYAML)); err != nil {
		t.Fatal(err)
	}
	if l.stopPulses == nil {
		t.Error("no pulse loop after reloading with a pulse binding")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if l.stopPulses != nil {
		t.Error("the pulse loop outlived Close")
	}
}

func TestDelayHoldsPulsesBack(t *testing.T) {
	l, d, now := pulseLights(t, "delay: 40ms\n"+pulseYAML)
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 1})
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; b != 0 {
		t.Errorf("flashed %v at once despite a 40ms delay", b)
	}
	*now = now.Add(40 * time.Millisecond)
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; b != 1 {
		t.Errorf("40ms later brightness = %v, want the flash", b)
	}
	// It fades from when it was shown, not from the event.
	*now = now.Add(300 * time.Millisecond)
	l.drawPulses()
	if b := d.last(t, "lamp").Brightness; math.Abs(b-math.Exp(-300.0/400)) > 1e-6 {
		t.Errorf("brightness = %v, want %v", b, math.Exp(-300.0/400))
	}
}

func TestDelayIsChecked(t *testing.T) {
	if err := loadErr("delay: 10s\n" + pulseYAML); err == nil || !strings.Contains(err.Error(), "delay") {
		t.Errorf("err = %v", err)
	}
}

// In a render faster than real time, pulses are drawn on the render's
// virtual clock, as it reaches each tick, rather than on the wall clock,
// which barely moves while the render runs.
func TestPulsesFollowAVirtualClock(t *testing.T) {
	v := &countingClock{Virtual: clock.NewVirtual(at(0))}
	l, d := newLights(t, pulseYAML, Options{Clock: v})
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 0.8})
	v.Advance(at(0).Add(pulseTick))
	want := 0.8 * math.Exp(-float64(pulseTick)/float64(400*time.Millisecond))
	if b := d.last(t, "lamp").Brightness; math.Abs(b-want) > 1e-6 {
		t.Errorf("one tick in, brightness = %v, want %v", b, want)
	}
	v.Advance(at(0).Add(3 * time.Second))
	if b := d.last(t, "lamp").Brightness; b > 0.01 {
		t.Errorf("3s in, brightness = %v, want it faded out", b)
	}
	// Once the lights close, nothing more is drawn, even mid-flash.
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 1})
	v.Advance(at(0).Add(3*time.Second + pulseTick))
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	n, scheduled := len(d.frames), v.scheduled
	v.Advance(at(0).Add(time.Minute))
	if len(d.frames) != n {
		t.Errorf("after Close, %d more frames were drawn", len(d.frames)-n)
	}
	if v.scheduled != scheduled {
		t.Errorf("after Close, the pulses were scheduled %d more times", v.scheduled-scheduled)
	}
}

// countingClock counts the functions scheduled on a virtual clock.
type countingClock struct {
	*clock.Virtual
	scheduled int
}

func (c *countingClock) AfterFunc(d time.Duration, f func()) {
	c.scheduled++
	c.Virtual.AfterFunc(d, f)
}

// Reloads that stop and restart the pulses within a tick leave one loop
// drawing them, not two.
func TestReloadedPulsesKeepOneLoopOnAVirtualClock(t *testing.T) {
	v := &countingClock{Virtual: clock.NewVirtual(at(0))}
	l, _ := newLights(t, pulseYAML, Options{Clock: v})
	if err := l.Reload(load(t, healthYAML)); err != nil {
		t.Fatal(err)
	}
	if err := l.Reload(load(t, pulseYAML)); err != nil {
		t.Fatal(err)
	}
	before := v.scheduled
	v.Advance(at(0).Add(10 * pulseTick))
	if got := v.scheduled - before; got != 10 {
		t.Errorf("over 10 ticks the pulses were scheduled %d times, want 10", got)
	}
}
