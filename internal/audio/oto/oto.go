// Package oto plays the speakers through Oto (github.com/ebitengine/oto),
// which needs no C compiler on macOS or Windows. Leave it out with the
// nooto build tag.
package oto

import (
	otov3 "github.com/ebitengine/oto/v3"

	"github.com/simonwistow/soundscape/internal/audio"
)

func init() {
	audio.RegisterBackend(audio.Backend{
		Name: "oto",
		Help: "Oto: pure Go on macOS and Windows, ALSA on Linux",
		Rank: 2,
		Open: open,
	})
}

type player struct {
	ctx *otov3.Context
	p   *otov3.Player
}

func open(sampleRate int, pipe *audio.Pipe) (audio.Player, error) {
	ctx, ready, err := otov3.NewContext(&otov3.NewContextOptions{
		SampleRate:   sampleRate,
		ChannelCount: 2,
		Format:       otov3.FormatFloat32LE,
	})
	if err != nil {
		return nil, err
	}
	<-ready
	p := ctx.NewPlayer(pipe)
	// Oto reads half a second ahead by default, which is half a second
	// between an event and hearing it; a tenth is plenty.
	p.SetBufferSize(sampleRate / 10 * 2 * 4)
	p.Play()
	return &player{ctx: ctx, p: p}, nil
}

func (p *player) Err() error   { return p.ctx.Err() }
func (p *player) Close() error { return p.p.Close() }
