package audio

import (
	"fmt"

	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{
			Name: "speakers", Options: []string{"backend"},
			Help: "play sample sounds, and note sounds with --soundfont, through the audio device (the default); backend=NAME picks the audio library",
			More: func() string { return "backends: " + backendList() },
		},
		Sink: func(s output.Spec, env output.Env) (output.Sink, error) {
			sp, err := NewSpeakers(env.SampleRate, s.Options["backend"])
			if err != nil {
				return nil, fmt.Errorf("opening the audio device: %w", err)
			}
			return sp, nil
		},
		Check: func(s output.Spec, _ output.Env) error {
			_, err := backendNamed(s.Options["backend"])
			return err
		},
		Once: true,
	})
}
