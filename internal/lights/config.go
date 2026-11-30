package lights

import (
	"bytes"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"time"

	"gopkg.in/yaml.v3"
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
// and whatever else its driver wants.
type Fixture struct {
	Driver        string
	MaxBrightness float64
	Options       map[string]string
}

// UnmarshalYAML takes driver and max_brightness out, and keeps every other
// key as a driver option.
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
		default:
			f.Options[k] = fmt.Sprint(v)
		}
	}
	return nil
}

// Palette is a list of stops, in order of At, that a binding's value
// picks a colour and brightness from, blending between the stops either
// side of it.
type Palette []Stop

type Stop struct {
	At         float64 `yaml:"at"`
	Color      string  `yaml:"color"`
	Brightness float64 `yaml:"brightness"`

	rgb RGB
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
// In pulse mode the fixture flashes with a sound's events instead, as
// bright as each note or sample is loud (or the palette's colour for
// that), fading away with time constant Decay (default 400ms). Pulses
// want a driver that updates many times a second, such as
// hue-entertainment.
type Binding struct {
	Fixture string        `yaml:"fixture"`
	Input   string        `yaml:"input"`
	Sound   string        `yaml:"sound"`
	Mode    string        `yaml:"mode"`
	Palette string        `yaml:"palette"`
	Color   string        `yaml:"color"`
	Rise    time.Duration `yaml:"rise"`
	Fall    time.Duration `yaml:"fall"`
	Decay   time.Duration `yaml:"decay"`
}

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

// Channels is what a theme offers lights to bind to.
type Channels struct {
	Inputs []string          // the theme's inputs, and its weather
	Sounds map[string]string // each sound's input, by sound name
}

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
			rgb, err := ParseColor(s.Color)
			if err != nil {
				add("palette %s, stop %d: %v", name, i+1, err)
			}
			s.rgb = rgb
			if s.At < 0 || s.At > 1 {
				add("palette %s, stop %d: at %v should be from 0 to 1", name, i+1, s.At)
			}
			if s.Brightness < 0 || s.Brightness > 1 {
				add("palette %s, stop %d: brightness %v should be from 0 to 1", name, i+1, s.Brightness)
			}
			if i > 0 && s.At <= p[i-1].At {
				add("palette %s, stop %d: at %v should be after the stop before (%v)", name, i+1, s.At, p[i-1].At)
			}
		}
	}

	bound := map[string]int{}
	for i, b := range c.Bindings {
		where := fmt.Sprintf("binding %d (%s)", i+1, b.Fixture)
		if _, ok := c.Fixtures[b.Fixture]; !ok {
			add("%s: no fixture %q", where, b.Fixture)
		}
		if prev, ok := bound[b.Fixture]; ok {
			add("%s: fixture %s is already driven by binding %d", where, b.Fixture, prev)
		}
		bound[b.Fixture] = i + 1
		if (b.Input == "") == (b.Sound == "") {
			add("%s: give an input or a sound, not both or neither", where)
		}
		switch b.Mode {
		case "", "ambient":
		case "pulse":
			if b.Sound == "" {
				add("%s: mode pulse flashes with a sound's events, so it needs a sound", where)
			}
		default:
			add("%s: mode %q should be ambient or pulse", where, b.Mode)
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
// set (a preview).
func (c Config) specs(driver string) []FixtureSpec {
	names := sortedKeys(c.Fixtures)
	out := make([]FixtureSpec, len(names))
	for i, n := range names {
		f := c.Fixtures[n]
		d := f.Driver
		if driver != "" {
			d = driver
		}
		out[i] = FixtureSpec{Name: n, Driver: d, Options: f.Options, MaxBrightness: f.MaxBrightness}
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
