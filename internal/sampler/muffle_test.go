package sampler

import (
	"math"
	"testing"

	"github.com/simonwistow/soundscape/internal/event"
)

const muffleRate = 44100

// sineSample is a second of a sine at hz, on both channels.
func sineSample(hz float64) *Sample {
	frames := make([]float32, muffleRate*2)
	for i := 0; i < muffleRate; i++ {
		v := float32(0.5 * math.Sin(2*math.Pi*hz*float64(i)/muffleRate))
		frames[i*2], frames[i*2+1] = v, v
	}
	return &Sample{Name: "sine", Frames: frames, Length: muffleRate}
}

// loopLevel plays a loop of a sine at hz with the given muffle for two
// seconds, and returns the RMS of its last second, once gain and muffle
// have settled.
func loopLevel(t *testing.T, hz, muffle float64) float64 {
	t.Helper()
	p := NewPlayer(muffleRate, 1)
	p.groups["g"] = &Group{Name: "g", Samples: []*Sample{sineSample(hz)}}
	if err := p.Send(event.Sample{Actor: "bed", Group: "g", Loop: true, Pitch: 1, Velocity: 1, Muffle: muffle}); err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, muffleRate*2)
	p.Render(buf)
	clear(buf)
	p.Render(buf)
	var sum float64
	for _, v := range buf {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(buf)))
}

// A muffled loop sounds as though from another room: its highs are cut,
// its lows hardly touched.
func TestMuffleCutsHighs(t *testing.T) {
	open := loopLevel(t, 4000, 0)
	muffled := loopLevel(t, 4000, 1)
	if muffled > open/4 {
		t.Errorf("a 4 kHz loop muffled is %.4f RMS, open %.4f; want under a quarter", muffled, open)
	}
	lowOpen := loopLevel(t, 100, 0)
	lowMuffled := loopLevel(t, 100, 1)
	if lowMuffled < lowOpen*0.7 {
		t.Errorf("a 100 Hz loop muffled is %.4f RMS, open %.4f; want most of it kept", lowMuffled, lowOpen)
	}
}

// Unmuffled, a loop plays exactly as it did before there was a muffle.
func TestNoMuffleChangesNothing(t *testing.T) {
	s := sineSample(4000)
	plain := newLoopVoice(1, "bed", s, 1, 1, 0, muffleRate)
	want := make([]float32, 4096)
	plain.render(want, 2048, muffleRate)

	p := NewPlayer(muffleRate, 1)
	p.groups["g"] = &Group{Name: "g", Samples: []*Sample{s}}
	if err := p.Send(event.Sample{Actor: "bed", Group: "g", Loop: true, Pitch: 1, Velocity: 1}); err != nil {
		t.Fatal(err)
	}
	got := make([]float32, 4096)
	p.Render(got)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("frame %d: %v, want %v", i/2, got[i], want[i])
		}
	}
}

// A loop already playing glides to a new muffle, and back again.
func TestMuffleFollowsTheLoop(t *testing.T) {
	p := NewPlayer(muffleRate, 1)
	p.groups["g"] = &Group{Name: "g", Samples: []*Sample{sineSample(4000)}}
	level := func() float64 {
		buf := make([]float32, muffleRate*2)
		p.Render(buf)
		var sum float64
		for _, v := range buf[muffleRate:] {
			sum += float64(v) * float64(v)
		}
		return math.Sqrt(sum / float64(muffleRate))
	}
	send := func(m float64) {
		if err := p.Send(event.Sample{Actor: "bed", Group: "g", Loop: true, Pitch: 1, Velocity: 1, Muffle: m}); err != nil {
			t.Fatal(err)
		}
	}
	send(0)
	level()
	open := level()
	send(1)
	level()
	muffled := level()
	send(0)
	level()
	back := level()
	if muffled > open/4 || math.Abs(back-open) > open*0.02 {
		t.Errorf("open %.4f, muffled %.4f, back %.4f; want muffled under a quarter and back as open", open, muffled, back)
	}
}
