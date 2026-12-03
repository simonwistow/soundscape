package audio

import (
	"fmt"
	"slices"
	"strings"
)

// Backend is a way to reach the computer's audio device: an audio library
// for the speakers to play through. Each registers itself from its own
// package (internal/audio/oto, internal/audio/malgo), which a build can
// leave out.
type Backend struct {
	Name string
	Help string
	// Rank orders backends for the default: the speakers use the highest
	// built in.
	Rank int
	// Open starts playing the mix from pipe: interleaved stereo float32
	// frames, little-endian, at sampleRate. It reads as the device wants
	// more, so the device paces the mix. A process opens one at most.
	Open func(sampleRate int, pipe *Pipe) (Player, error)
}

// Player plays a pipe until it's closed. One may also report, with
// Err() error, a failure that stopped it playing.
type Player interface {
	Close() error
}

var backends = map[string]Backend{}

// RegisterBackend makes an audio backend available to the speakers. It
// panics on a name that's taken.
func RegisterBackend(b Backend) {
	if b.Name == "" || b.Open == nil {
		panic("audio: a backend needs a Name and an Open")
	}
	if _, ok := backends[b.Name]; ok {
		panic(fmt.Sprintf("audio: backend %q registered twice", b.Name))
	}
	backends[b.Name] = b
}

// Backends returns the backends built in, the default first.
func Backends() []Backend {
	out := make([]Backend, 0, len(backends))
	for _, b := range backends {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b Backend) int {
		if a.Rank != b.Rank {
			return b.Rank - a.Rank
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// backendNamed finds a backend, or the default for "".
func backendNamed(name string) (Backend, error) {
	all := Backends()
	if len(all) == 0 {
		return Backend{}, fmt.Errorf("this soundscape was built without an audio backend, so it can't play through the speakers: give another --output, such as console")
	}
	if name == "" {
		return all[0], nil
	}
	if b, ok := backends[name]; ok {
		return b, nil
	}
	return Backend{}, fmt.Errorf("no audio backend %q (this soundscape has %s)", name, backendList())
}

// backendList names the backends built in, the default first.
func backendList() string {
	var names []string
	for i, b := range Backends() {
		n := b.Name
		if i == 0 {
			n += " (the default)"
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
