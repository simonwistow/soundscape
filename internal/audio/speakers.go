package audio

import (
	"encoding/binary"
	"math"
)

// pipeBlocks is how many mixed blocks may queue for the audio device:
// enough to ride out scheduling hiccups (about 46 ms), little enough that a
// new event is heard promptly.
const pipeBlocks = 4

// Speakers is a Sink that plays the mix through the default audio device,
// with one of the backends. Its Write blocks while the device has enough
// queued, so the device paces the mix.
type Speakers struct {
	pipe   *Pipe
	player Player
	bytes  []byte
}

// NewSpeakers opens the audio device with the named backend, or the
// default for "". A process can only do this once.
func NewSpeakers(sampleRate int, backend string) (*Speakers, error) {
	b, err := backendNamed(backend)
	if err != nil {
		return nil, err
	}
	pipe := NewPipe(pipeBlocks * BlockFrames * 2 * 4)
	player, err := b.Open(sampleRate, pipe)
	if err != nil {
		return nil, err
	}
	return &Speakers{pipe: pipe, player: player}, nil
}

func (s *Speakers) Write(frames []float32) error {
	// A backend whose device has failed says so, rather than leaving the
	// mix to block on a pipe that no one reads.
	if e, ok := s.player.(interface{ Err() error }); ok {
		if err := e.Err(); err != nil {
			return err
		}
	}
	if cap(s.bytes) < len(frames)*4 {
		s.bytes = make([]byte, len(frames)*4)
	}
	b := s.bytes[:len(frames)*4]
	for i, v := range frames {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(v))
	}
	_, err := s.pipe.Write(b)
	return err
}

func (s *Speakers) Close() error {
	s.pipe.Close()
	return s.player.Close()
}

func (s *Speakers) pacesMix() {}
