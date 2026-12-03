package audio

import (
	"errors"
	"strings"
	"testing"
)

// fakePlayer is a backend's player that reads nothing.
type fakePlayer struct{ err error }

func (p *fakePlayer) Err() error   { return p.err }
func (p *fakePlayer) Close() error { return nil }

// withBackends swaps in a set of backends for one test.
func withBackends(t *testing.T, bs ...Backend) {
	t.Helper()
	saved := backends
	backends = map[string]Backend{}
	t.Cleanup(func() { backends = saved })
	for _, b := range bs {
		RegisterBackend(b)
	}
}

func fake(name string, rank int, opened *string) Backend {
	return Backend{Name: name, Rank: rank, Open: func(int, *Pipe) (Player, error) {
		*opened = name
		return &fakePlayer{}, nil
	}}
}

func TestSpeakersUseTheHighestRankedBackendByDefault(t *testing.T) {
	var opened string
	withBackends(t, fake("low", 1, &opened), fake("high", 2, &opened))
	if _, err := NewSpeakers(44100, ""); err != nil || opened != "high" {
		t.Errorf("default opened %q, %v; want high", opened, err)
	}
	if _, err := NewSpeakers(44100, "low"); err != nil || opened != "low" {
		t.Errorf("backend=low opened %q, %v", opened, err)
	}
	_, err := NewSpeakers(44100, "jack")
	if err == nil || !strings.Contains(err.Error(), "high (the default), low") {
		t.Errorf("an unknown backend gave %v; want it to list the others", err)
	}
}

func TestSpeakersWithoutABackend(t *testing.T) {
	withBackends(t)
	_, err := NewSpeakers(44100, "")
	if err == nil || !strings.Contains(err.Error(), "built without an audio backend") {
		t.Errorf("err = %v", err)
	}
}

// A backend whose device has failed stops the speakers, rather than the
// mix blocking on a pipe no one reads.
func TestSpeakersReportABackendsFailure(t *testing.T) {
	p := &fakePlayer{}
	withBackends(t, Backend{Name: "x", Open: func(int, *Pipe) (Player, error) { return p, nil }})
	s, err := NewSpeakers(44100, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(make([]float32, 4)); err != nil {
		t.Fatal(err)
	}
	p.err = errors.New("the audio device stopped")
	if err := s.Write(make([]float32, 4)); err == nil {
		t.Error("Write carried on after the device failed")
	}
}

func TestPipeTryReadDoesntWait(t *testing.T) {
	p := NewPipe(16)
	b := make([]byte, 8)
	if n := p.TryRead(b); n != 0 {
		t.Errorf("empty pipe read %d bytes", n)
	}
	_, _ = p.Write([]byte{1, 2, 3})
	if n := p.TryRead(b); n != 3 || b[2] != 3 {
		t.Errorf("read %d bytes %v, want the 3 queued", n, b[:n])
	}
}
