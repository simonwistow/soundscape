package midi

import (
	"fmt"
	"log"

	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{Name: "midi-file", Target: "PATH", Help: "write note and cc sounds to a Standard MIDI File"},
		Open: func(s output.Spec, env output.Env) (output.Output, error) {
			return midiFile{NewVirtualOutput(s.Target, env.Clock)}, nil
		},
		Offline:    output.Always,
		WritesFile: true,
	})
	output.Register(output.Kind{
		Kind: spec.Kind{Name: "midi", Target: "PORT", Help: "send note and cc sounds to a MIDI port, live (soundscape midi ports lists them)"},
		Open: func(s output.Spec, _ output.Env) (output.Output, error) { return live(OpenPort(s.Target)) },
	})
	output.Register(output.Kind{
		Kind: spec.Kind{Name: "midi-virtual", Target: "NAME", Help: "create a virtual MIDI port and send note and cc sounds to it, live (macOS and Linux)"},
		Open: func(s output.Spec, _ output.Env) (output.Output, error) { return live(OpenVirtual(s.Target)) },
	})
}

func live(l *LiveOutput, err error) (output.Output, error) {
	if err != nil {
		return nil, err
	}
	log.Printf("midi: sending to %s", l)
	return l, nil
}

// midiFile says when the file is written.
type midiFile struct{ *VirtualOutput }

func (m midiFile) Close() error {
	if err := m.VirtualOutput.Close(); err != nil {
		return fmt.Errorf("failed to write %s: %w", m.path, err)
	}
	log.Printf("midi: wrote %s", m.path)
	return nil
}
