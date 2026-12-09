// Package mp3 encodes the mix as constant-bitrate stereo MP3 with shine, a
// pure-Go encoder, for a recording or a stream to write wherever it needs.
package mp3

import (
	"fmt"
	"io"
	"math"
	"slices"

	shine "github.com/braheezy/shine-mp3/pkg/mp3"
)

// DefaultBitrate is the MP3 bitrate, in kbps, unless an output asks for
// another. Shine is a simple encoder; at 256 kbps it was indistinguishable
// from LAME by ear on the forest storm, rain included.
const DefaultBitrate = 256

// Bitrates are the bitrates MPEG-1 Layer III allows, in kbps, in the
// order of the frame header's bitrate index (which starts at 1).
var Bitrates = []int{32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}

// FrameSamples is how many frames shine encodes at a time, at MPEG-1
// sample rates.
const FrameSamples = 1152

// gain undoes shine's +1 dB, so an MP3 plays back as loud as the mix
// (and a WAV of it).
var gain = math.Pow(10, -1.0/20)

// Check reports whether MP3 can be encoded at sampleRate and bitrate:
// 32000, 44100 or 48000 Hz, and one of MPEG-1's bitrates, from 32 to
// 320 kbps.
func Check(sampleRate, bitrate int) error {
	if sampleRate != 32000 && sampleRate != 44100 && sampleRate != 48000 {
		return fmt.Errorf("MP3 can't be encoded at %d Hz", sampleRate)
	}
	if !slices.Contains(Bitrates, bitrate) {
		return fmt.Errorf("MP3 bitrate %d isn't one of %v kbps", bitrate, Bitrates)
	}
	return nil
}

// Encoder encodes the mix to MP3 and writes it to an io.Writer.
type Encoder struct {
	w       io.Writer
	enc     *shine.Encoder
	pending []int16 // interleaved, up to one encoder frame
	err     error
}

// NewEncoder starts encoding to w, at a sample rate and bitrate that
// Check accepts.
func NewEncoder(w io.Writer, sampleRate, bitrate int) (*Encoder, error) {
	if err := Check(sampleRate, bitrate); err != nil {
		return nil, err
	}
	return &Encoder{
		w:       w,
		enc:     newShine(sampleRate, bitrate, slices.Index(Bitrates, bitrate)+1),
		pending: make([]int16, 0, FrameSamples*2),
	}, nil
}

// newShine makes a stereo shine encoder at the given bitrate. Shine's
// NewEncoder always sets up 128 kbps, so the bitrate and the frame sizes
// that follow from it are set again here, as its NewEncoder works them out.
func newShine(sampleRate, bitrate, bitrateIndex int) *shine.Encoder {
	enc := shine.NewEncoder(sampleRate, 2)
	enc.Mpeg.Bitrate = int64(bitrate)
	enc.Mpeg.BitrateIndex = int64(bitrateIndex)
	slots := float64(enc.Mpeg.GranulesPerFrame) * 576 / float64(sampleRate) * float64(bitrate) * 1000 / float64(enc.Mpeg.BitsPerSlot)
	enc.Mpeg.WholeSlotsPerFrame = int64(slots)
	enc.Mpeg.FracSlotsPerFrame = slots - float64(enc.Mpeg.WholeSlotsPerFrame)
	enc.Mpeg.SlotLag = -enc.Mpeg.FracSlotsPerFrame
	return enc
}

// Write encodes interleaved stereo frames in [-1, 1]. Once a write to w
// has failed, every Write returns that error.
func (e *Encoder) Write(frames []float32) error {
	if e.err != nil {
		return e.err
	}
	for _, v := range frames {
		s := math.Round(float64(v) * gain * 32767)
		e.pending = append(e.pending, int16(min(max(s, -32768), 32767)))
		if len(e.pending) == cap(e.pending) {
			if err := e.encode(); err != nil {
				return err
			}
		}
	}
	return nil
}

// encode encodes one full frame from pending. (Shine's own Write takes
// half a frame at a time in stereo, so it isn't used.)
func (e *Encoder) encode() error {
	data, n := e.enc.EncodeBufferInterleaved(e.pending)
	e.pending = e.pending[:0]
	if _, err := e.w.Write(data[:n]); err != nil {
		e.err = err
		return err
	}
	return nil
}

// Close encodes what's left, padded with silence. It doesn't close w.
func (e *Encoder) Close() error {
	if e.err != nil {
		return e.err
	}
	// One frame for the remainder, then one of silence: shine holds back
	// the last few bytes of each frame until the next one, and the end of
	// the audio is delayed by the encoder's filters.
	for range 2 {
		for len(e.pending) < cap(e.pending) {
			e.pending = append(e.pending, 0)
		}
		if err := e.encode(); err != nil {
			return err
		}
	}
	return nil
}
