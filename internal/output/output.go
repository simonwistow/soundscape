// Package output defines the sound-output abstraction: something that can
// realise abstract event.Event values as audio, MIDI, or anything else. The
// theme engine only ever depends on this interface, never on a concrete
// backend.
package output

import (
	"fmt"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
)

type Output interface {
	Send(event.Event) error
}

// InputObserver is implemented by outputs that want the theme's inputs,
// not just its events, such as lights that drift with a whole input
// rather than flash with each sound. The engine calls OnInputs once per
// tick, after the mapping has conditioned the inputs into 0..1 and the
// theme's weather has been added to them. in is the observer's to keep:
// the engine doesn't touch it again.
type InputObserver interface {
	OnInputs(t time.Time, in map[string]float64)
}

// Console is a development backend that just prints events, so a theme can
// be exercised with no audio hardware at all.
type Console struct{}

func NewConsole() *Console {
	return &Console{}
}

func (c *Console) Send(e event.Event) error {
	fmt.Println(e.Describe())
	return nil
}

// Discard drops every event, for a run that only records telemetry.
type Discard struct{}

func (Discard) Send(event.Event) error { return nil }
