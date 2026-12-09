package record

import (
	"bufio"
	"errors"
	"fmt"
	"os"

	"github.com/simonwistow/soundscape/internal/mp3"
)

// MP3 records constant-bitrate stereo MP3 with shine, a pure-Go encoder.
type MP3 struct {
	path string
	f    *os.File
	w    *bufio.Writer
	enc  *mp3.Encoder
}

// CreateMP3 starts an MP3 recording at path. sampleRate must be 32000,
// 44100 or 48000, and bitrate one of MPEG-1's, from 32 to 320 kbps.
func CreateMP3(path string, sampleRate, bitrate int) (*MP3, error) {
	if err := mp3.Check(sampleRate, bitrate); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(f, 64*1024)
	enc, err := mp3.NewEncoder(w, sampleRate, bitrate)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &MP3{path: path, f: f, w: w, enc: enc}, nil
}

// Write encodes interleaved stereo frames in [-1, 1].
func (m *MP3) Write(frames []float32) error {
	if err := m.enc.Write(frames); err != nil {
		return fmt.Errorf("%s: %w", m.path, err)
	}
	return nil
}

// Close encodes what's left, padded with silence, and finishes the file.
func (m *MP3) Close() error {
	// An encoding error has already been returned by Write; the file is
	// still flushed and closed.
	_ = m.enc.Close()
	err := errors.Join(m.w.Flush(), m.f.Close())
	if err != nil {
		return fmt.Errorf("%s: %w", m.path, err)
	}
	return nil
}
