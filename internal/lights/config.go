package lights

import (
	"bytes"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/simonwistow/soundscape/internal/output"
)

// Config is a lights file: the fixtures there are, the palettes to colour
// them with, and which channel drives each one.
//
//	fixtures:
//	  lamp: { driver: hue, light: "Study Hue Lamp", max_brightness: 0.8 }
//	palettes:
//	  health:
//	    - { at: 0.0, color: "#2ecc40", brightness: 0.25 }
//	    - { at: 0.5, color: "#ff4136", brightness: 0.25 }
//	    - { at: 1.0, color: "#ff4136", brightness: 1.0 }
//	bindings:
//	  - { fixture: lamp, input: trouble, palette: health, rise: 60s, fall: 5m }
//	quiet: { from: "23:00", to: "07:00", max_brightness: 0.1 }
type Config struct {
	Fixtures map[string]Fixture `yaml:"fixtures"`
	Palettes map[string]Palette `yaml:"palettes"`
	Bindings []Binding          `yaml:"bindings"`
	Quiet    *Quiet             `yaml:"quiet"`
	// Delay holds pulses back, to line them up with sound that takes
	// longer to reach the ear (an audio buffer, Bluetooth headphones)
	// than light takes to reach the eye.
	Delay time.Duration `yaml:"delay"`
}

// Fixture is one fixture's entry: its driver, an optional brightness cap,
// how many segments to draw it in, which way up they go, and whatever
// else its driver wants.
type Fixture struct {
	Driver        string
	MaxBrightness float64
	// Pixels is how many segments the engine draws the fixture in; 0
	// means as many as its driver has.
	Pixels int
	// Reverse puts segment 1 at the driver's last pixel rather than its
	// first, for a light that's the other way up.
	Reverse bool
	Options map[string]string
}

// UnmarshalYAML takes driver, max_brightness, pixels and reverse out, and
// keeps every other key as a driver option.
func (f *Fixture) UnmarshalYAML(n *yaml.Node) error {
	var raw map[string]any
	if err := n.Decode(&raw); err != nil {
		return err
	}
	f.Options = map[string]string{}
	for k, v := range raw {
		switch k {
		case "driver":
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("line %d: driver should be a name", n.Line)
			}
			f.Driver = s
		case "max_brightness":
			switch b := v.(type) {
			case int:
				f.MaxBrightness = float64(b)
			case float64:
				f.MaxBrightness = b
			default:
				return fmt.Errorf("line %d: max_brightness should be a number from 0 to 1", n.Line)
			}
		case "pixels":
			p, ok := v.(int)
			if !ok || p < 1 || p > maxPixels {
				return fmt.Errorf("line %d: pixels should be a whole number from 1 to %d", n.Line, maxPixels)
			}
			f.Pixels = p
		case "reverse":
			r, ok := v.(bool)
			if !ok {
				return fmt.Errorf("line %d: reverse should be true or false", n.Line)
			}
			f.Reverse = r
		default:
			f.Options[k] = fmt.Sprint(v)
		}
	}
	return nil
}

// maxPixels bounds a fixture's segments.
const maxPixels = 1024

// Palette maps a binding's value to a colour and brightness: a list of
// stops, in order, each at a value. A stop with At blends from the stop
// before it; a stop with From is a threshold, where the colour changes at
// once and holds until the next stop.
type Palette []Stop

type Stop struct {
	At    *float64 `yaml:"at"`
	From  *float64 `yaml:"from"`
	Color string   `yaml:"color"`
	// Brightness is optional: a stop without one keeps the brightness of
	// the stop before it (or full, for the first).
	Brightness *float64 `yaml:"brightness"`

	pos    float64 // At or From
	jump   bool    // From: no blend from the stop before
	bright float64
	rgb    RGB
}

// Binding drives a fixture from a channel: a theme input (or weather), or
// the input a theme sound follows.
//
// In ambient mode (the default) the fixture shows the palette's colour
// for the channel's value, eased in with time constant Rise when the
// value goes up and Fall when it comes down, on top of the mapping's own
// smoothing. A Color instead of a palette shows that colour, at a
// brightness that follows the value.
//
// Meter mode fills the fixture's segments from the first as the value
// rises, each in the palette's colour for its height. Spread mode draws
// a stretch of the palette Width wide along them, centred on the value.
// Both ease as ambient mode does.
//
// In pulse mode the fixture flashes with a sound's events instead, as
// bright as each note or sample is loud (or the palette's colour for
// that), fading away with time constant Decay (default 400ms). With
// Climb, each flash travels from the first segment to the last over that
// long. Pulses want a driver that updates many times a second, such as
// hue-entertainment.
//
// Segments, counting from 1, limits a binding to some of the fixture's
// segments, so that several bindings can share a fixture; the default is
// all of them. Hysteresis holds a colour past a palette's threshold
// until the value falls that far below it, so that a value hovering at
// the threshold doesn't flicker.
type Binding struct {
	Fixture    string        `yaml:"fixture"`
	Input      string        `yaml:"input"`
	Sound      string        `yaml:"sound"`
	Mode       string        `yaml:"mode"`
	Palette    string        `yaml:"palette"`
	Color      string        `yaml:"color"`
	Rise       time.Duration `yaml:"rise"`
	Fall       time.Duration `yaml:"fall"`
	Decay      time.Duration `yaml:"decay"`
	Segments   []int         `yaml:"segments"`
	Width      *float64      `yaml:"width"`
	Climb      time.Duration `yaml:"climb"`
	Hysteresis *float64      `yaml:"hysteresis"`
}

const (
	defaultWidth      = 0.3
	defaultHysteresis = 0.03
)

// width is how much of the palette a spread binding shows.
func (b Binding) width() float64 {
	if b.Width == nil {
		return defaultWidth
	}
	return *b.Width
}

// hysteresis is how far below a threshold the value has to fall before
// the colour goes back.
func (b Binding) hysteresis() float64 {
	if b.Hysteresis == nil {
		return defaultHysteresis
	}
	return *b.Hysteresis
}

// pulse reports whether the binding flashes with events, rather than
// following an input.
func (b Binding) pulse() bool { return b.Mode == "pulse" }

// Quiet caps every fixture's brightness between From and To, local time
// ("23:00" to "07:00" spans midnight).
type Quiet struct {
	From          string  `yaml:"from"`
	To            string  `yaml:"to"`
	MaxBrightness float64 `yaml:"max_brightness"`

	from, to int // minutes past midnight
}

// Load reads and checks a lights file. It doesn't know the theme, so
// Check whether its channels exist separately.
func Load(fsys fs.FS, file string) (Config, error) {
	b, err := fs.ReadFile(fsys, file)
	if err != nil {
		return Config{}, err
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("%s: %w", file, err)
	}
	if issues := c.validate(); len(issues) > 0 {
		return Config{}, fmt.Errorf("%s: %w", file, joinIssues(issues))
	}
	return c, nil
}

// Channels is what a theme and mapping offer lights to bind to.
type Channels = output.Names

// Check reports bindings to channels the theme doesn't have.
func (c Config) Check(ch Channels) []error {
	var issues []error
	for i, b := range c.Bindings {
		switch {
		case b.Input != "" && !slices.Contains(ch.Inputs, b.Input):
			issues = append(issues, fmt.Errorf("binding %d (%s): the theme has no input %q (it has %v)", i+1, b.Fixture, b.Input, ch.Inputs))
		case b.Sound != "":
			if _, ok := ch.Sounds[b.Sound]; !ok {
				issues = append(issues, fmt.Errorf("binding %d (%s): the theme has no sound %q (it has %v)", i+1, b.Fixture, b.Sound, sortedKeys(ch.Sounds)))
			}
		}
	}
	return issues
}

// validate checks the file on its own, and fills in the parsed colours
// and times.
func (c *Config) validate() []error {
	var issues []error
	add := func(format string, args ...any) { issues = append(issues, fmt.Errorf(format, args...)) }

	if len(c.Fixtures) == 0 {
		add("no fixtures")
	}
	for _, name := range sortedKeys(c.Fixtures) {
		f := c.Fixtures[name]
		if f.Driver == "" {
			add("fixture %s: no driver (have %v)", name, Drivers())
		}
		if f.MaxBrightness < 0 || f.MaxBrightness > 1 {
			add("fixture %s: max_brightness %v should be from 0 to 1", name, f.MaxBrightness)
		}
	}

	for _, name := range sortedKeys(c.Palettes) {
		p := c.Palettes[name]
		if len(p) == 0 {
			add("palette %s: no stops", name)
		}
		for i := range p {
			s := &p[i]
			where := fmt.Sprintf("palette %s, stop %d", name, i+1)
			rgb, err := ParseColor(s.Color)
			if err != nil {
				add("%s: %v", where, err)
			}
			s.rgb = rgb
			key := "at"
			switch {
			case (s.At == nil) == (s.From == nil):
				add("%s: give at (to blend from the stop before) or from (to change at once), not both or neither", where)
				continue
			case s.At != nil:
				s.pos = *s.At
			default:
				s.pos, s.jump, key = *s.From, true, "from"
			}
			if s.pos < 0 || s.pos > 1 {
				add("%s: %s %v should be from 0 to 1", where, key, s.pos)
			}
			switch {
			case s.Brightness != nil:
				s.bright = *s.Brightness
				if s.bright < 0 || s.bright > 1 {
					add("%s: brightness %v should be from 0 to 1", where, s.bright)
				}
			case i > 0:
				s.bright = p[i-1].bright
			default:
				s.bright = 1
			}
			if i > 0 && s.pos <= p[i-1].pos {
				add("%s: %s %v should be after the stop before (%v)", where, key, s.pos, p[i-1].pos)
			}
		}
	}

	// bound is which binding drives each fixture's segments, by fixture
	// and then segment (0 for a binding to all of them).
	bound := map[string]map[int]int{}
	for i, b := range c.Bindings {
		where := fmt.Sprintf("binding %d (%s)", i+1, b.Fixture)
		f, ok := c.Fixtures[b.Fixture]
		if !ok {
			add("%s: no fixture %q", where, b.Fixture)
		}
		if bound[b.Fixture] == nil {
			bound[b.Fixture] = map[int]int{}
		}
		segs := b.Segments
		if len(segs) == 0 {
			segs = []int{0}
		}
		for _, s := range segs {
			if len(b.Segments) > 0 && (s < 1 || (f.Pixels > 0 && s > f.Pixels)) {
				add("%s: segment %d should be from 1 to the fixture's pixels", where, s)
			}
			for other, prev := range bound[b.Fixture] {
				if prev == i+1 {
					if other == s {
						add("%s: segment %d is listed twice", where, s)
					}
					continue
				}
				if other == s || other == 0 || s == 0 {
					add("%s: fixture %s is already driven by binding %d%s", where, b.Fixture, prev, segmentNote(s, other))
					break
				}
			}
			if _, dup := bound[b.Fixture][s]; !dup {
				bound[b.Fixture][s] = i + 1
			}
		}
		if (b.Input == "") == (b.Sound == "") {
			add("%s: give an input or a sound, not both or neither", where)
		}
		switch b.Mode {
		case "", "ambient", "meter", "spread":
		case "pulse":
			if b.Sound == "" {
				add("%s: mode pulse flashes with a sound's events, so it needs a sound", where)
			}
		default:
			add("%s: mode %q should be ambient, meter, spread or pulse", where, b.Mode)
		}
		if b.Width != nil && (b.Mode != "spread" || *b.Width < 0 || *b.Width > 1) {
			add("%s: width is for mode spread, from 0 to 1", where)
		}
		if b.Climb != 0 && (!b.pulse() || b.Climb < 0) {
			add("%s: climb is for mode pulse, and can't be negative", where)
		}
		if b.Hysteresis != nil && (*b.Hysteresis < 0 || *b.Hysteresis > 0.5) {
			add("%s: hysteresis %v should be from 0 to 0.5", where, *b.Hysteresis)
		}
		switch {
		case b.Palette != "" && b.Color != "":
			add("%s: give a palette or a color, not both", where)
		case b.Palette != "":
			if _, ok := c.Palettes[b.Palette]; !ok {
				add("%s: no palette %q", where, b.Palette)
			}
		case b.Color != "":
			if _, err := ParseColor(b.Color); err != nil {
				add("%s: %v", where, err)
			}
		default:
			add("%s: give a palette or a color", where)
		}
		if b.Rise < 0 || b.Fall < 0 || b.Decay < 0 {
			add("%s: rise, fall and decay can't be negative", where)
		}
	}

	if c.Delay < 0 || c.Delay > 5*time.Second {
		add("delay %v should be from 0 to 5s", c.Delay)
	}

	if q := c.Quiet; q != nil {
		var err error
		if q.from, err = minutes(q.From); err != nil {
			add("quiet: from: %v", err)
		}
		if q.to, err = minutes(q.To); err != nil {
			add("quiet: to: %v", err)
		}
		if q.MaxBrightness < 0 || q.MaxBrightness > 1 {
			add("quiet: max_brightness %v should be from 0 to 1", q.MaxBrightness)
		}
	}
	return issues
}

// segmentNote says which segment two bindings both drive, if it's one in
// particular.
func segmentNote(s, other int) string {
	if s != 0 && s == other {
		return fmt.Sprintf(" (segment %d)", s)
	}
	return ""
}

// minutes parses "HH:MM" into minutes past midnight.
func minutes(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("%q should be a time like 23:00", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// covers reports whether t falls in the quiet hours.
func (q *Quiet) covers(t time.Time) bool {
	m := t.Hour()*60 + t.Minute()
	if q.from <= q.to {
		return m >= q.from && m < q.to
	}
	return m >= q.from || m < q.to
}

// specs returns the fixtures in name order, every one on driver if it's
// set (a preview). A preview can't ask the real driver how many segments
// a fixture has, so one that doesn't say gets as many as its bindings use.
func (c Config) specs(driver string) []FixtureSpec {
	names := sortedKeys(c.Fixtures)
	out := make([]FixtureSpec, len(names))
	for i, n := range names {
		f := c.Fixtures[n]
		d, pixels := f.Driver, f.Pixels
		if driver != "" {
			d = driver
			if pixels == 0 {
				for _, b := range c.Bindings {
					if b.Fixture == n && len(b.Segments) > 0 {
						pixels = max(pixels, slices.Max(b.Segments))
					}
				}
			}
		}
		out[i] = FixtureSpec{Name: n, Driver: d, Options: f.Options, MaxBrightness: f.MaxBrightness, Pixels: pixels}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func joinIssues(issues []error) error {
	if len(issues) == 1 {
		return issues[0]
	}
	msg := fmt.Sprintf("%d problems:", len(issues))
	for _, e := range issues {
		msg += "\n  - " + e.Error()
	}
	return fmt.Errorf("%s", msg)
}
