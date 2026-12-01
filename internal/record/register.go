package record

import (
	"log"

	"github.com/simonwistow/soundscape/internal/audio"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{Name: "file", Target: "PATH", Options: []string{"bitrate"}, Help: "record what the speakers play to a .wav or .mp3 file, even without speakers; bitrate is the MP3's, in kbps (default 256)"},
		Check: func(s output.Spec, env output.Env) error {
			return Check(s.Target, env.SampleRate, s.Options)
		},
		Sink: func(s output.Spec, env output.Env) (output.Sink, error) {
			sink, err := Create(s.Target, env.SampleRate, s.Options)
			if err != nil {
				return nil, err
			}
			log.Printf("recording to %s", s.Target)
			return logged{sink, s.Target}, nil
		},
		Offline:    output.Always,
		WritesFile: true,
	})
}

// logged says when the file is written.
type logged struct {
	audio.Sink
	path string
}

func (l logged) Close() error {
	if err := l.Sink.Close(); err != nil {
		return err
	}
	log.Printf("wrote %s", l.path)
	return nil
}
