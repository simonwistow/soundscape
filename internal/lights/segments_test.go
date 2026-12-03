package lights

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
)

// The colour experiments: thresholds, and fixtures in segments.

const thresholdYAML = `
fixtures: { lamp: { driver: fake } }
palettes:
  errors:
    - { at: 0.0, color: "#2ecc40", brightness: 0.3 }
    - { at: 0.6, color: "#ffb000" }
    - { from: 0.8, color: "#ff0000", brightness: 0.9 }
bindings:
  - { fixture: lamp, input: trouble, palette: errors }
`

func TestPaletteThresholds(t *testing.T) {
	p := load(t, thresholdYAML).Palettes["errors"]
	amber, _ := ParseColor("#ffb000")
	cases := []struct {
		v          float64
		hex        string
		brightness float64
	}{
		{0, "#2ecc40", 0.3},
		{0.6, "#ffb000", 0.3}, // no brightness: the stop before's
		{0.7, "#ffb000", 0.3}, // past the last blend, holds until the threshold
		{0.7999, "#ffb000", 0.3},
		{0.8, "#ff0000", 0.9}, // at the threshold, at once
		{1, "#ff0000", 0.9},
	}
	for _, c := range cases {
		px := p.at(c.v)
		if px.Color.Hex() != c.hex || math.Abs(px.Brightness-c.brightness) > 1e-9 {
			t.Errorf("at(%v) = %s %.3f, want %s %.3f", c.v, px.Color.Hex(), px.Brightness, c.hex, c.brightness)
		}
	}
	// Blending towards a stop with at still blends.
	if px := p.at(0.3); px.Color.Hex() == "#2ecc40" || px.Color == amber {
		t.Errorf("at(0.3) = %s, want a blend of green and amber", px.Color.Hex())
	}
}

func TestFirstStopWithoutBrightnessIsFull(t *testing.T) {
	p := load(t, `
fixtures: { lamp: { driver: fake } }
palettes: { p: [ { at: 0, color: "#ffffff" } ] }
`).Palettes["p"]
	if b := p.at(0).Brightness; b != 1 {
		t.Errorf("brightness = %v, want 1", b)
	}
}

// A value hovering just under a threshold it has crossed keeps the colour,
// until it falls the hysteresis below it.
func TestHysteresisHoldsAThreshold(t *testing.T) {
	l, d := newLights(t, thresholdYAML, Options{})
	steps := []struct {
		v   float64
		hex string
	}{
		{0.79, "#ffb000"},
		{0.81, "#ff0000"},
		{0.79, "#ff0000"}, // within 0.03 of 0.8: held
		{0.78, "#ff0000"},
		{0.76, "#ffb000"}, // below 0.77: back
		{0.79, "#ffb000"}, // and it has to reach 0.8 again
	}
	for i, s := range steps {
		l.OnInputs(at(i), map[string]float64{"trouble": s.v})
		if got := d.last(t, "lamp").Color.Hex(); got != s.hex {
			t.Errorf("step %d, trouble %v: %s, want %s", i, s.v, got, s.hex)
		}
	}
}

func TestHysteresisCanBeTurnedOff(t *testing.T) {
	l, d := newLights(t, strings.Replace(thresholdYAML, "palette: errors }", "palette: errors, hysteresis: 0 }", 1), Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 0.81})
	l.OnInputs(at(1), map[string]float64{"trouble": 0.7999})
	if got := d.last(t, "lamp").Color.Hex(); got != "#ffb000" {
		t.Errorf("with no hysteresis, just under the threshold shows %s", got)
	}
}

const meterYAML = `
fixtures: { signe: { driver: fake, channels: 3 } }
palettes:
  p:
    - { at: 0, color: "#00ff00", brightness: 1 }
    - { at: 1, color: "#ff0000", brightness: 1 }
bindings:
  - { fixture: signe, input: trouble, palette: p, mode: meter }
`

func TestMeterFillsFromTheBottom(t *testing.T) {
	l, d := newLights(t, meterYAML, Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 0.5})
	px := d.lastAll(t, "signe")
	if len(px) != 3 {
		t.Fatalf("sent %d pixels, want the driver's 3", len(px))
	}
	want := []float64{1, 0.5, 0}
	for i, p := range px {
		if math.Abs(p.Brightness-want[i]) > 1e-9 {
			t.Errorf("segment %d brightness %v, want %v", i+1, p.Brightness, want[i])
		}
	}
	p := load(t, meterYAML).Palettes["p"]
	if px[0].Color != p.at(1.0/6).Color || px[1].Color != p.at(0.5).Color {
		t.Errorf("segments are %s %s, want the palette's colour for their heights", px[0].Color.Hex(), px[1].Color.Hex())
	}
}

func TestSpreadCentresThePaletteOnTheValue(t *testing.T) {
	l, d := newLights(t, strings.Replace(meterYAML, "mode: meter", "mode: spread, width: 0.6", 1), Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 0.5})
	px := d.lastAll(t, "signe")
	p := load(t, meterYAML).Palettes["p"]
	for i, v := range []float64{0.3, 0.5, 0.7} {
		if px[i].Color != p.at(v).Color {
			t.Errorf("segment %d is %s, want the palette at %v, %s", i+1, px[i].Color.Hex(), v, p.at(v).Color.Hex())
		}
	}
}

func TestBindingsShareAFixtureBySegment(t *testing.T) {
	l, d := newLights(t, `
fixtures: { signe: { driver: fake, channels: 3 } }
bindings:
  - { fixture: signe, input: trouble, color: "#ff0000", segments: [1] }
  - { fixture: signe, input: activity, color: "#0000ff", segments: [2, 3] }
`, Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 0.2, "activity": 0.9})
	px := d.lastAll(t, "signe")
	if px[0].Color.Hex() != "#ff0000" || px[0].Brightness != 0.2 ||
		px[1].Color.Hex() != "#0000ff" || px[2].Brightness != 0.9 {
		t.Errorf("signe = %v; want trouble on the bottom and activity above", px)
	}
}

func TestSegmentsAreChecked(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"overlap": {`
fixtures: { signe: { driver: fake, pixels: 3 } }
bindings:
  - { fixture: signe, input: a, color: "#ffffff", segments: [1, 2] }
  - { fixture: signe, input: b, color: "#ffffff", segments: [2, 3] }
`, "already driven by binding 1 (segment 2)"},
		"all and some": {`
fixtures: { signe: { driver: fake } }
bindings:
  - { fixture: signe, input: a, color: "#ffffff" }
  - { fixture: signe, input: b, color: "#ffffff", segments: [2] }
`, "already driven by binding 1"},
		"past the pixels": {`
fixtures: { signe: { driver: fake, pixels: 3 } }
bindings: [ { fixture: signe, input: a, color: "#ffffff", segments: [4] } ]
`, "segment 4 should be from 1"},
		"twice": {`
fixtures: { signe: { driver: fake } }
bindings: [ { fixture: signe, input: a, color: "#ffffff", segments: [1, 1] } ]
`, "segment 1 is listed twice"},
		"width without spread": {`
fixtures: { signe: { driver: fake } }
bindings: [ { fixture: signe, input: a, color: "#ffffff", width: 0.2 } ]
`, "width is for mode spread"},
		"climb without pulse": {`
fixtures: { signe: { driver: fake } }
bindings: [ { fixture: signe, input: a, color: "#ffffff", climb: 1s } ]
`, "climb is for mode pulse"},
		"at and from": {`
fixtures: { signe: { driver: fake } }
palettes: { p: [ { at: 0, from: 0, color: "#ffffff" } ] }
`, "give at"},
		"bad pixels":  {"fixtures: { signe: { driver: fake, pixels: 0 } }\n", "pixels should be"},
		"bad reverse": {"fixtures: { signe: { driver: fake, reverse: yes please } }\n", "reverse should be"},
	}
	for name, c := range cases {
		err := loadErr(c.yaml)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, c.want)
		}
	}
}

// Only the driver knows how many pixels a fixture has, so a segment past
// them is caught when the lights open.
func TestSegmentPastTheDriversPixels(t *testing.T) {
	_, err := New(load(t, `
fixtures: { signe: { driver: fake, channels: 3 } }
bindings: [ { fixture: signe, input: a, color: "#ffffff", segments: [4] } ]
`), Options{})
	if err == nil || !strings.Contains(err.Error(), "segment 4, but signe has 3") {
		t.Errorf("err = %v", err)
	}
}

// A fixture drawn in 3 segments on a driver with 6 pixels, the other way
// up: segment 1 lands on the last two.
func TestReverseAndResample(t *testing.T) {
	l, d := newLights(t, `
fixtures: { signe: { driver: fake, channels: 6, pixels: 3, reverse: true } }
bindings: [ { fixture: signe, input: trouble, color: "#ffffff", mode: meter } ]
`, Options{})
	l.OnInputs(at(0), map[string]float64{"trouble": 1.0 / 3})
	var got []float64
	for _, p := range d.lastAll(t, "signe") {
		got = append(got, p.Brightness)
	}
	want := []float64{0, 0, 0, 0, 1, 1}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("pixels' brightness %v, want %v", got, want)
		}
	}
}

func TestClimbingPulse(t *testing.T) {
	l, d, now := pulseLights(t, `
fixtures: { signe: { driver: fake, channels: 3 } }
bindings: [ { fixture: signe, sound: birds, mode: pulse, color: "#ffffff", decay: 400ms, climb: 200ms } ]
`)
	_ = l.Send(event.Sample{Actor: "birds", Velocity: 1})
	l.drawPulses()
	px := d.lastAll(t, "signe")
	if px[0].Brightness != 1 || px[1].Brightness != 0 || px[2].Brightness != 0 {
		t.Errorf("at once: %v, want just the bottom lit", px)
	}
	*now = now.Add(200 * time.Millisecond)
	l.drawPulses()
	px = d.lastAll(t, "signe")
	if px[2].Brightness != 1 || math.Abs(px[0].Brightness-math.Exp(-0.5)) > 1e-9 {
		t.Errorf("after the climb: %v, want the top lit and the bottom fading", px)
	}
}

func TestPulseForgetsFadedFlashes(t *testing.T) {
	l, _, now := pulseLights(t, pulseYAML)
	for range 5 {
		_ = l.Send(event.Sample{Actor: "birds", Velocity: 1})
	}
	*now = now.Add(time.Minute)
	l.drawPulses()
	if n := len(l.bindings[bindingKey(l.cfg.Bindings[0])].flashes); n != 0 {
		t.Errorf("%d flashes kept a minute later", n)
	}
}

func TestConsoleShowsSegments(t *testing.T) {
	var buf bytes.Buffer
	old := consoleOut
	consoleOut = &buf
	defer func() { consoleOut = old }()
	l, _ := newLights(t, strings.Replace(meterYAML, "channels: 3", "pixels: 3", 1), Options{Preview: true})
	l.OnInputs(at(0), map[string]float64{"trouble": 0.5})
	out := buf.String()
	if !strings.Contains(out, "*signe [") || !strings.Contains(out, "|··]") || !strings.Contains(out, "100% 50% 0%") {
		t.Errorf("console printed %q", out)
	}
}

// A reload that binds past a fixture's pixels is refused, and the lights
// carry on as they were.
func TestReloadChecksSegments(t *testing.T) {
	yaml := `
fixtures: { signe: { driver: fake, channels: 3 } }
bindings: [ { fixture: signe, input: a, color: "#ffffff", segments: [SEG] } ]
`
	l, _ := newLights(t, strings.Replace(yaml, "SEG", "3", 1), Options{})
	err := l.Reload(load(t, strings.Replace(yaml, "SEG", "4", 1)))
	if err == nil || !strings.Contains(err.Error(), "segment 4, but signe has 3") {
		t.Errorf("err = %v", err)
	}
	if got := l.cfg.Bindings[0].Segments; got[0] != 3 {
		t.Errorf("after a refused reload the binding has segments %v, want the old [3]", got)
	}
}

// A preview can't ask a fixture's own driver how many segments it has, so
// a fixture that doesn't say gets as many as its bindings use.
func TestPreviewSizesFixturesFromTheirSegments(t *testing.T) {
	var buf bytes.Buffer
	old := consoleOut
	consoleOut = &buf
	defer func() { consoleOut = old }()
	yaml := `
fixtures: { signe: { driver: hue-entertainment, area: A, light: L } }
bindings:
  - { fixture: signe, input: a, color: "#ff0000", segments: [1, 2] }
  - { fixture: signe, input: b, color: "#0000ff", segments: [3] }
`
	l, _ := newLights(t, yaml, Options{Preview: true})
	l.OnInputs(at(0), map[string]float64{"a": 1, "b": 0.5})
	if out := buf.String(); !strings.Contains(out, "100% 100% 50%") {
		t.Errorf("console printed %q, want three segments", out)
	}
}
