package output

import (
	"fmt"
	"slices"

	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/spec"
)

// Spec is one --output, such as speakers, osc:localhost:57120,prefix=/forest
// or midi-virtual:soundscape (see package spec for the syntax).
type Spec = spec.Spec

// Names is what a theme and mapping offer an output to bind to by name.
type Names struct {
	Inputs []string          // the theme's inputs and weather, and the mapping's other inputs
	Sounds map[string]string // each sound's input, by sound name
}

// Env is what a run gives an output to open with.
type Env struct {
	// Clock times the outputs' notes: the wall clock, or a render's.
	Clock      clock.Clock
	SampleRate int
	Names      Names
}

// Sink takes the mix of the sample player and SoundFont synth, as the
// speakers or an audio file do. It's audio.Sink, which this package
// can't import.
type Sink interface {
	Write(frames []float32) error
	Close() error
}

// Kind is one kind of --output, which the package that implements it
// registers in init(). It has an Open, for an output that takes events,
// or a Sink, for one that takes the audio mix.
type Kind struct {
	spec.Kind
	Open func(Spec, Env) (Output, error)
	Sink func(Spec, Env) (Sink, error)
	// Check, if set, checks a spec before anything is opened.
	Check func(Spec, Env) error
	// Offline reports whether the output can take events as fast as
	// they come, rather than as they'd happen, for a fast render; nil
	// means it can't.
	Offline func(Spec) bool
	// NoEvents means it takes no events, only (as a TickObserver) the
	// raw metrics: a run with nothing else prints its events.
	NoEvents bool
	// Once means it can only be given once.
	Once bool
	// WritesFile means its target is a file, which only one output may
	// write to.
	WritesFile bool
}

// Always is an Offline for a kind that's always offline.
func Always(Spec) bool { return true }

var kinds = map[string]Kind{}

// Register makes a kind of output available to --output. It panics on a
// name that's taken.
func Register(k Kind) {
	if k.Name == "" || (k.Open == nil) == (k.Sink == nil) {
		panic("output: a kind needs a Name, and an Open or a Sink")
	}
	if _, ok := kinds[k.Name]; ok {
		panic(fmt.Sprintf("output: %q registered twice", k.Name))
	}
	kinds[k.Name] = k
}

// Lookup finds a kind of output by name.
func Lookup(name string) (Kind, bool) {
	k, ok := kinds[name]
	return k, ok
}

// Kinds returns the --output kinds' names, sorted.
func Kinds() []string {
	names := make([]string, 0, len(kinds))
	for n := range kinds {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func set() spec.Set {
	s := spec.Set{Flag: "--output", Noun: "output"}
	for _, name := range Kinds() {
		s.Kinds = append(s.Kinds, kinds[name].Kind)
	}
	return s
}

// Help describes every kind of --output, for the flag's usage.
func Help() string { return set().Help() }

// ParseSpec parses one --output value.
func ParseSpec(s string) (Spec, error) { return set().Parse(s) }

// ParseSpecs parses every --output value, defaulting to speakers when
// there are none, and checks they make sense together.
func ParseSpecs(values []string) ([]Spec, error) {
	if len(values) == 0 {
		values = []string{"speakers"}
	}
	var specs []Spec
	seen := make(map[string]bool)
	for _, v := range values {
		spec, err := ParseSpec(v)
		if err != nil {
			return nil, err
		}
		k := kinds[spec.Kind]
		if k.Once && seen[spec.Kind] {
			return nil, fmt.Errorf("--output %s given twice", spec.Kind)
		}
		seen[spec.Kind] = true
		if k.WritesFile {
			if seen["path:"+spec.Target] {
				return nil, fmt.Errorf("--output %s: more than one output writes to %s", v, spec.Target)
			}
			seen["path:"+spec.Target] = true
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// Offline reports whether every output can take events as fast as they
// come, rather than as they'd happen.
func Offline(specs []Spec) bool {
	for _, s := range specs {
		k := kinds[s.Kind]
		if k.Offline == nil || !k.Offline(s) {
			return false
		}
	}
	return true
}

// Rebinder is an output that binds to the theme's inputs or sounds by
// name, and has to hear when a hot reload changes them.
type Rebinder interface {
	Rebind(Names)
}

// Watcher is an output with files of its own, to hot-reload when they
// change.
type Watcher interface {
	Files() []string
	Reload(path string) error
}

// TickObserver is an output that wants each tick's raw metrics, before
// the mapping conditions them, as a telemetry recording does.
type TickObserver interface {
	OnTick(timestamp int64, metrics map[string]float64)
}

func init() {
	Register(Kind{
		Kind:    spec.Kind{Name: "console", Help: "print every event"},
		Open:    func(Spec, Env) (Output, error) { return NewConsole(), nil },
		Offline: Always,
		Once:    true,
	})
}
