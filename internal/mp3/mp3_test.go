package mp3

import (
	"bytes"
	"math"
	"strings"
	"testing"
)

// tone is n frames of a 440 Hz tone on the left and 660 Hz on the right.
func tone(n int) []float32 {
	out := make([]float32, n*2)
	for i := range n {
		t := float64(i) / 44100
		out[2*i] = float32(0.5 * math.Sin(2*math.Pi*440*t))
		out[2*i+1] = float32(0.5 * math.Sin(2*math.Pi*660*t))
	}
	return out
}

func TestEncoder(t *testing.T) {
	for _, bitrate := range []int{128, 192, 256, 320} {
		var buf bytes.Buffer
		enc, err := NewEncoder(&buf, 44100, bitrate)
		if err != nil {
			t.Fatal(err)
		}
		in := tone(2 * 44100)
		for i := 0; i < len(in); i += 1024 {
			if err := enc.Write(in[i:min(i+1024, len(in))]); err != nil {
				t.Fatal(err)
			}
		}
		if err := enc.Close(); err != nil {
			t.Fatal(err)
		}

		b := buf.Bytes()
		// An MPEG-1 Layer III frame header: sync, then the bitrate index.
		if b[0] != 0xFF || b[1]&0xFE != 0xFA {
			t.Fatalf("%d kbps: doesn't start with an MPEG-1 Layer III frame: % x", bitrate, b[:4])
		}
		wantIndex := map[int]byte{128: 9, 192: 11, 256: 13, 320: 14}[bitrate]
		if got := b[2] >> 4; got != wantIndex {
			t.Errorf("%d kbps: bitrate index %d, want %d", bitrate, got, wantIndex)
		}

		// Two seconds, plus up to two frames of padding at the end.
		frames := math.Ceil(2*44100/1152.0) + 1
		want := frames * 1152 / 44100 * float64(bitrate) * 1000 / 8
		if math.Abs(float64(len(b))-want) > 4 {
			t.Errorf("%d kbps: %d bytes, want about %.0f", bitrate, len(b), want)
		}
	}
}

func TestCheck(t *testing.T) {
	if err := Check(44100, DefaultBitrate); err != nil {
		t.Errorf("Check(44100, %d): %v", DefaultBitrate, err)
	}
	if err := Check(22050, 128); err == nil {
		t.Error("Check(22050, 128) = nil, want an error")
	}
	if err := Check(44100, 200); err == nil || !strings.Contains(err.Error(), "isn't one of") {
		t.Errorf("Check(44100, 200) = %v, want an error mentioning \"isn't one of\"", err)
	}
}
