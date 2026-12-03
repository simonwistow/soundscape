// Package malgo plays the speakers through miniaudio
// (github.com/gen2brain/malgo), which follows the system's default output
// when it changes. It needs cgo, and a C compiler to build, and adds
// miniaudio to the binary, so it's only built in with the malgo build tag:
// oto, the default, follows the default output too.
package malgo

import (
	"errors"
	"sync"

	ma "github.com/gen2brain/malgo"

	"github.com/simonwistow/soundscape/internal/audio"
)

func init() {
	audio.RegisterBackend(audio.Backend{
		Name: "malgo",
		Help: "miniaudio: follows the default output when it changes; needs cgo",
		Rank: 1,
		Open: open,
	})
}

type player struct {
	ctx *ma.AllocatedContext
	dev *ma.Device

	mu      sync.Mutex
	closing bool
	err     error
}

func open(sampleRate int, pipe *audio.Pipe) (audio.Player, error) {
	ctx, err := ma.InitContext(nil, ma.ContextConfig{}, nil)
	if err != nil {
		return nil, err
	}
	cfg := ma.DefaultDeviceConfig(ma.Playback)
	cfg.Playback.Format = ma.FormatF32
	cfg.Playback.Channels = 2
	cfg.SampleRate = uint32(sampleRate)
	p := &player{ctx: ctx}
	dev, err := ma.InitDevice(ctx.Context, cfg, ma.DeviceCallbacks{
		// The device's own thread asks for more as it plays: give it
		// what's queued, and silence for anything the mix hasn't caught up
		// with, rather than holding the device up.
		Data: func(out, _ []byte, _ uint32) {
			n := pipe.TryRead(out)
			clear(out[n:])
		},
		Stop: p.stopped,
	})
	if err != nil {
		_ = ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	p.dev = dev
	if err := dev.Start(); err != nil {
		dev.Uninit()
		_ = ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	return p, nil
}

// stopped hears that the device stopped: a failure, unless it's closing.
func (p *player) stopped() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closing {
		p.err = errors.New("the audio device stopped")
	}
}

func (p *player) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *player) Close() error {
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	p.dev.Uninit()
	err := p.ctx.Uninit()
	p.ctx.Free()
	return err
}
