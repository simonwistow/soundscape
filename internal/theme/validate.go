package theme

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// ValidationError is one problem found by Validate. Sound names the
// sound it belongs to, or is empty for theme-level problems.
type ValidationError struct {
	Sound string
	Msg   string
}

func (e ValidationError) Error() string {
	if e.Sound == "" {
		return e.Msg
	}
	return fmt.Sprintf("%s: %s", e.Sound, e.Msg)
}

// Validate checks a loaded Theme for the kinds of mistakes that would
// otherwise only surface as a silent no-op or a confusing runtime error:
// missing/duplicate names, sounds with no input, weather and moods that
// don't follow the mapping's inputs, inverted
// ranges, out-of-range MIDI values, sounds on one channel asking for
// different instruments, unknown behaviour/output kinds, and
// sample_group directories that don't exist or have no .wav files.
//
// Whether a theme's inputs are actually provided depends on the mapping
// it's played with; see mapping.Unbound and Required.
//
// It intentionally does not flag an inverted min_value/max_value on a
// continuous sound: that's how two sample_loop sounds are set up to
// crossfade against each other (see themes/forest/theme.yaml).
func Validate(t Theme) []error {
	var errs []error

	if strings.TrimSpace(t.Name) == "" {
		errs = append(errs, ValidationError{Msg: "theme name is required"})
	}
	if len(t.Sounds) == 0 {
		errs = append(errs, ValidationError{Msg: "theme defines no sounds"})
	}

	errs = append(errs, validatePrograms(t)...)
	errs = append(errs, validateWeather(t)...)
	errs = append(errs, validateMood(t)...)
	errs = append(errs, validateOptional(t)...)

	soundNames := make(map[string]bool)
	for _, snd := range t.Sounds {
		label := snd.Name
		if label == "" {
			label = "<unnamed sound>"
			errs = append(errs, ValidationError{Msg: "a sound has no name"})
		} else if soundNames[snd.Name] {
			errs = append(errs, ValidationError{Sound: snd.Name, Msg: "duplicate sound name"})
		}
		soundNames[snd.Name] = true

		if snd.Input == "" {
			errs = append(errs, ValidationError{Sound: label, Msg: "sound has no input"})
		}

		errs = append(errs, validateApplies(label, snd)...)
		if snd.Muffle != "" && (snd.Type != "continuous" || snd.Output != "sample_loop") {
			errs = append(errs, ValidationError{Sound: label, Msg: "muffle is for sample_loop sounds"})
		}
		switch snd.Type {
		case "probabilistic":
			errs = append(errs, validateProbabilistic(t.FS(), label, snd)...)
		case "continuous":
			errs = append(errs, validateContinuous(t.FS(), label, snd)...)
		case "flock":
			errs = append(errs, validateFlock(t.FS(), label, snd)...)
		case "crowd":
			errs = append(errs, validateCrowd(t.FS(), label, snd)...)
		default:
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"unknown behaviour type %q (expected probabilistic, continuous, flock or crowd)", snd.Type)})
		}
	}

	return errs
}

// validateOptional checks that each optional input is one the theme uses,
// and is listed once.
func validateOptional(t Theme) []error {
	var errs []error
	used := Inputs(t)
	seen := make(map[string]bool)
	for _, name := range t.OptionalInputs {
		switch {
		case seen[name]:
			errs = append(errs, ValidationError{Msg: fmt.Sprintf("optional input %q is listed twice", name)})
		case !slices.Contains(used, name):
			errs = append(errs, ValidationError{Msg: fmt.Sprintf(
				"optional input %q isn't used by any sound, weather or mood", name)})
		}
		seen[name] = true
	}
	return errs
}

func validateProbabilistic(fsys fs.FS, label string, s Sound) []error {
	var errs []error

	if s.Rate == nil {
		errs = append(errs, ValidationError{Sound: label, Msg: "probabilistic sound has no rate"})
	} else if s.Rate.Min > s.Rate.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid rate range: min (%v) > max (%v)", s.Rate.Min, s.Rate.Max)})
	}
	switch s.Trigger {
	case "", "events":
	default:
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"unknown trigger %q (expected events, or none for the rate)", s.Trigger)})
	}
	if s.MinGap < 0 {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf("min_gap %v is negative", s.MinGap)})
	}
	if s.MaxQueued < 0 {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf("max_queued %d is negative", s.MaxQueued)})
	}
	return append(errs, validateCalls(fsys, label, s, "probabilistic")...)
}

// validateCalls checks what probabilistic and flock sounds have in common:
// each event is a single call, a note or a sample.
func validateCalls(fsys fs.FS, label string, s Sound, kind string) []error {
	var errs []error

	if s.Velocity != nil && s.Velocity.Min > s.Velocity.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid velocity range: min (%v) > max (%v)", s.Velocity.Min, s.Velocity.Max)})
	}
	if s.PitchJitter != nil && s.PitchJitter.Min > s.PitchJitter.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid pitch_jitter range: min (%v) > max (%v)", s.PitchJitter.Min, s.PitchJitter.Max)})
	}

	switch s.Output {
	case "", "note":
		if len(s.Notes) == 0 {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf("note-output %s sound has no notes", kind)})
		}
		for _, n := range s.Notes {
			if n < 0 || n > 127 {
				errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
					"invalid MIDI note %d (expected 0-127)", n)})
			}
		}
		if s.Channel < 0 || s.Channel > 15 {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"invalid MIDI channel %d (expected 0-15)", s.Channel)})
		}
	case "sample":
		errs = append(errs, validateSampleGroup(fsys, label, s.SampleGroup)...)
	default:
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"unknown output %q for %s sound (expected note or sample)", s.Output, kind)})
	}

	return errs
}

func validateFlock(fsys fs.FS, label string, s Sound) []error {
	var errs []error

	if s.Rate == nil {
		errs = append(errs, ValidationError{Sound: label, Msg: "flock has no rate (flocks arriving per second)"})
	} else if s.Rate.Min > s.Rate.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid rate range: min (%v) > max (%v)", s.Rate.Min, s.Rate.Max)})
	}
	if s.Size == nil {
		errs = append(errs, ValidationError{Sound: label, Msg: "flock has no size (members per flock)"})
	} else if s.Size.Min < 1 || s.Size.Min > s.Size.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid size range: min (%v), max (%v) (expected 1 <= min <= max)", s.Size.Min, s.Size.Max)})
	}
	if s.Pass == nil {
		errs = append(errs, ValidationError{Sound: label, Msg: "flock has no pass (seconds it takes to go by)"})
	} else if s.Pass.Min <= 0 || s.Pass.Min > s.Pass.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid pass range: min (%v), max (%v) (expected 0 < min <= max)", s.Pass.Min, s.Pass.Max)})
	}
	if s.CallRate <= 0 {
		errs = append(errs, ValidationError{Sound: label, Msg: "flock has no call_rate (calls per member per second)"})
	}
	return append(errs, validateCalls(fsys, label, s, "flock")...)
}

func validateCrowd(fsys fs.FS, label string, s Sound) []error {
	var errs []error

	// rate is optional: without it, the crowd never has an outburst.
	if s.Rate != nil && s.Rate.Min > s.Rate.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid rate range: min (%v) > max (%v)", s.Rate.Min, s.Rate.Max)})
	}
	if s.Size == nil {
		errs = append(errs, ValidationError{Sound: label, Msg: "crowd has no size (people there)"})
	} else if s.Size.Min < 0 || s.Size.Max < 1 || s.Size.Min > s.Size.Max {
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"invalid size range: min (%v), max (%v) (expected 0 <= min <= max, max >= 1)", s.Size.Min, s.Size.Max)})
	}
	if s.CallRate <= 0 {
		errs = append(errs, ValidationError{Sound: label, Msg: "crowd has no call_rate (calls per person per second)"})
	}

	return append(errs, validateCalls(fsys, label, s, "crowd")...)
}

// validateWeather checks each weather's settings, and that its name is
// its own: not another weather's, and not an input it's derived from, so
// weather is always made from the mapping's inputs.
func validateWeather(t Theme) []error {
	var errs []error
	names := make(map[string]bool)
	for _, w := range t.Weather {
		names[w.Name] = true
	}

	seen := make(map[string]bool)
	for _, w := range t.Weather {
		label := "weather " + w.Name
		bad := func(msg string, args ...any) {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(msg, args...)})
		}
		switch {
		case strings.TrimSpace(w.Name) == "":
			label = "<unnamed weather>"
			errs = append(errs, ValidationError{Msg: "a weather has no name"})
		case seen[w.Name]:
			bad("duplicate weather name")
		}
		seen[w.Name] = true

		switch {
		case w.Input == "":
			bad("weather has no input")
		case names[w.Input]:
			bad("input %q is weather itself; weather can only follow the mapping's inputs", w.Input)
		}
		if w.Build <= 0 {
			bad("build must be more than 0 seconds")
		}
		if w.Clear <= 0 {
			bad("clear must be more than 0 seconds")
		}
		if w.Gusts < 0 || w.Gusts > 1 {
			bad("invalid gusts %v (expected 0-1)", w.Gusts)
		}
	}
	return errs
}

// appliesTo lists the settings that only some kinds of sound use, and
// which kinds those are, so one set on another kind of sound - where it
// would be silently ignored - is an error.
var appliesTo = []struct {
	setting string
	isSet   func(Sound) bool
	types   []string
}{
	{"spread", func(s Sound) bool { return s.Spread }, []string{"probabilistic"}},
	{"size", func(s Sound) bool { return s.Size != nil }, []string{"flock", "crowd"}},
	{"pass", func(s Sound) bool { return s.Pass != nil }, []string{"flock"}},
	{"call_rate", func(s Sound) bool { return s.CallRate != 0 }, []string{"flock", "crowd"}},
	{"trigger", func(s Sound) bool { return s.Trigger != "" }, []string{"probabilistic"}},
	{"min_gap", func(s Sound) bool { return s.MinGap != 0 }, []string{"probabilistic"}},
	{"max_queued", func(s Sound) bool { return s.MaxQueued != 0 }, []string{"probabilistic"}},
}

func validateApplies(label string, s Sound) []error {
	var errs []error
	for _, a := range appliesTo {
		if a.isSet(s) && !slices.Contains(a.types, s.Type) {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"%s only applies to %s sounds", a.setting, strings.Join(a.types, " and "))})
		}
	}
	return errs
}

func validateContinuous(fsys fs.FS, label string, s Sound) []error {
	var errs []error

	switch s.Output {
	case "", "cc":
		if s.Controller < 0 || s.Controller > 127 {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"invalid MIDI CC controller %d (expected 0-127)", s.Controller)})
		}
		if s.Channel < 0 || s.Channel > 15 {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"invalid MIDI channel %d (expected 0-15)", s.Channel)})
		}
	case "sample_loop":
		errs = append(errs, validateSampleGroup(fsys, label, s.SampleGroup)...)
	default:
		errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
			"unknown output %q for continuous sound (expected cc or sample_loop)", s.Output)})
	}

	return errs
}

func validateSampleGroup(fsys fs.FS, label, dir string) []error {
	if dir == "" {
		return []error{ValidationError{Sound: label, Msg: "sample-output sound has no sample_group"}}
	}

	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return []error{ValidationError{Sound: label, Msg: fmt.Sprintf("sample_group %q: %v", dir, err)}}
	}

	count := 0
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".wav") {
			count++
		}
	}
	if count == 0 {
		return []error{ValidationError{Sound: label, Msg: fmt.Sprintf("sample_group %q has no .wav files", dir)}}
	}
	return nil
}

// validatePrograms checks program and bank values, and that sounds sharing
// a channel don't ask for different instruments: a program belongs to the
// channel, so only one of them could get its way.
func validatePrograms(t Theme) []error {
	var errs []error
	type instrument struct{ bank, program int }
	byChannel := make(map[int]instrument)
	setBy := make(map[int]string)

	for _, s := range t.Sounds {
		label := s.Name
		if label == "" {
			label = "<unnamed sound>"
		}
		if s.Program == nil {
			if s.Bank != 0 {
				errs = append(errs, ValidationError{Sound: label, Msg: "bank is set but program isn't"})
			}
			continue
		}
		if s.Output == "sample" || s.Output == "sample_loop" {
			errs = append(errs, ValidationError{Sound: label, Msg: "program only applies to note and cc sounds"})
			continue
		}
		if *s.Program < 0 || *s.Program > 127 {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"invalid MIDI program %d (expected 0-127)", *s.Program)})
		}
		if s.Bank < 0 || s.Bank > 127 {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"invalid MIDI bank %d (expected 0-127)", s.Bank)})
		}

		want := instrument{s.Bank, *s.Program}
		if have, ok := byChannel[s.Channel]; ok && have != want {
			errs = append(errs, ValidationError{Sound: label, Msg: fmt.Sprintf(
				"channel %d already plays bank %d program %d for %s; sounds sharing a channel share its instrument",
				s.Channel, have.bank, have.program, setBy[s.Channel])})
			continue
		}
		byChannel[s.Channel] = want
		setBy[s.Channel] = label
	}
	return errs
}

// validateMood checks a theme's mood, if it has one, and that no weather
// takes the names of the inputs a mood provides. Like weather, a mood can
// only follow the mapping's inputs.
func validateMood(t Theme) []error {
	var errs []error
	for _, w := range t.Weather {
		if slices.Contains(MoodProvides, w.Name) {
			errs = append(errs, ValidationError{Sound: "weather " + w.Name, Msg: fmt.Sprintf(
				"weather name %q belongs to the mood", w.Name)})
		}
		// Weather runs before the mood, so it would never see these.
		if slices.Contains(MoodProvides, w.Input) {
			errs = append(errs, ValidationError{Sound: "weather " + w.Name, Msg: fmt.Sprintf(
				"input %q belongs to the mood; weather can only follow the mapping's inputs", w.Input)})
		}
	}

	m := t.Mood
	if m == nil {
		return errs
	}
	bad := func(msg string, args ...any) {
		errs = append(errs, ValidationError{Sound: "mood", Msg: fmt.Sprintf(msg, args...)})
	}
	isWeather := func(name string) bool {
		return slices.ContainsFunc(t.Weather, func(w Weather) bool { return w.Name == name })
	}
	for _, in := range []struct{ setting, name string }{{"threat", m.Threat}, {"recovering", m.Recovering}, {"fresh", m.Fresh}} {
		switch {
		case in.name == "":
			if in.setting == "threat" {
				bad("mood has no threat input")
			}
		case slices.Contains(MoodProvides, in.name):
			bad("%s %q is one of the mood's own inputs; a mood can only follow the mapping's inputs", in.setting, in.name)
		case isWeather(in.name):
			bad("%s %q is weather; a mood can only follow the mapping's inputs", in.setting, in.name)
		}
	}
	if m.Recovering != "" && m.Recovering == m.Threat {
		bad("recovering must differ from threat")
	}
	if m.Fresh != "" && (m.Fresh == m.Threat || m.Fresh == m.Recovering) {
		bad("fresh must differ from threat and recovering")
	}
	if m.Fresh == "" && (m.Thin != 0 || m.Fade != 0) {
		bad("thin and fade are for fresh; set fresh too")
	}
	if m.Thin < 0 || m.Thin >= 1 {
		bad("invalid thin %v (expected 0 or more, under 1)", m.Thin)
	}
	if m.Fade < 0 {
		bad("fade can't be negative")
	}
	if m.Threshold <= 0 || m.Threshold > 1 {
		bad("invalid threshold %v (expected more than 0, up to 1)", m.Threshold)
	}
	if m.Crossfade <= 0 {
		bad("crossfade must be more than 0 seconds")
	}
	for _, d := range []struct {
		setting string
		value   float64
	}{{"confirm", m.Confirm}, {"hold", m.Hold}, {"settle", m.Settle}} {
		if d.value < 0 {
			bad("%s can't be negative", d.setting)
		}
	}
	return errs
}
