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

// tally counts each sound's samples, the loudest each loop has been, and
// the moods that have fully faded in.
type tally struct {
	mu      sync.Mutex
	sounds  map[string]int
	loops   map[string]float64
	visited map[string]bool
}

func (t *tally) Send(e event.Event) error {
	if s, ok := e.(event.Sample); ok {
		t.mu.Lock()
		if s.Loop {
			t.loops[s.Actor] = max(t.loops[s.Actor], s.Velocity)
		} else {
			t.sounds[s.Actor]++
		}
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

// Offline, the simulation plays the forest's beds, production sounds,
// village and industry: over half an hour the mood turns to threat,
// recovers and calms again, every event sound plays, and the machinery
// runs.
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
	out := &tally{sounds: map[string]int{}, loops: map[string]float64{}, visited: map[string]bool{}}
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
		"hand-bell", "footsteps", "pen", "woodblock", "knocking",
		"steam", "clank", "buzzer",
	} {
		if out.sounds[sound] == 0 {
			t.Errorf("%s never played", sound)
		}
	}
	for _, loop := range []string{"machinery-hum", "hammering"} {
		if out.loops[loop] == 0 {
			t.Errorf("%s never played", loop)
		}
	}
	t.Logf("sounds in 30 minutes: %v", out.sounds)
}
