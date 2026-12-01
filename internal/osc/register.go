package osc

import (
	"log"

	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{Name: "osc", Target: "HOST:PORT", Options: []string{"prefix"}, Help: "send every event as an OSC message over UDP; prefix starts every address (default /soundscape)"},
		Open: func(s output.Spec, _ output.Env) (output.Output, error) {
			prefix := "/soundscape"
			if p, ok := s.Options["prefix"]; ok {
				prefix = p
			}
			o, err := Dial(s.Target, prefix)
			if err != nil {
				return nil, err
			}
			log.Printf("osc: sending to %s", o)
			return o, nil
		},
	})
}
