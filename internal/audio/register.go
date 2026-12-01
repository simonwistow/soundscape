package audio

import (
	"fmt"

	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{Name: "speakers", Help: "play sample sounds, and note sounds with --soundfont, through the audio device (the default)"},
		Sink: func(_ output.Spec, env output.Env) (output.Sink, error) {
			s, err := NewSpeakers(env.SampleRate)
			if err != nil {
				return nil, fmt.Errorf("opening the audio device: %w", err)
			}
			return s, nil
		},
		Once: true,
	})
}
