package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/theme"
)

// tally counts each sound's samples, and the moods that have fully faded
// in.
type tally struct {
	mu      sync.Mutex
	sounds  map[string]int
	visited map[string]bool
}

func (t *tally) Send(e event.Event) error {
	if s, ok := e.(event.Sample); ok && !s.Loop {
		t.mu.Lock()
		t.sounds[s.Actor]++
		t.mu.Unlock()
	}
	return nil
}

func (t *tally) OnInputs(_ time.Time, in map[string]float64) {
	for _, name := range theme.MoodInputs {
		if in[name] > 0.99 {
			t.visited[name] = true
		}
	}
}

// Offline, the simulation plays the forest's beds and production sounds:
// over half an hour the mood turns to threat, recovers and calms again,
// and every production sound plays.
func TestSimulationPlaysForestProductionSounds(t *testing.T) {
	repo := os.DirFS(filepath.Join("..", ".."))
	m, err := mapping.Load(repo, "mappings/simulate.yaml")
	if err != nil {
		t.Fatal(err)
	}
	forest, err := theme.Load(repo, "themes/forest/theme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	out := &tally{sounds: map[string]int{}, visited: map[string]bool{}}
	engine := theme.NewEngineWithSeed(forest, out, 1)
	start := time.Unix(1_000_000, 0)
	vc := clock.NewVirtual(start)
	engine.UseClock(vc)
	cond := mapping.NewConditioner(m)

	sim := &source.Simulation{}
	for i := 0; i < 30*60; i++ {
		_, raw, _ := sim.Step()
		ts := start.Unix() + int64(i)
		vc.Advance(time.Unix(ts, 0))
		engine.Process(ts, cond.Apply(raw))
	}
	vc.Advance(start.Add(31 * time.Minute))

	for _, mood := range theme.MoodInputs {
		if !out.visited[mood] {
			t.Errorf("the mood never fully reached %s", mood)
		}
	}
	for _, sound := range []string{
		"crows", "grass", "raven", "magpies", "chime", "frogs",
		"creaking-branch", "tawny-owl", "blackbird-alarm",
	} {
		if out.sounds[sound] == 0 {
			t.Errorf("%s never played", sound)
		}
	}
	t.Logf("sounds in 30 minutes: %v", out.sounds)
}
