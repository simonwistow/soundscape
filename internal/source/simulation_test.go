package source

import "testing"

// The simulation's incidents level is on for about four minutes in every
// twenty, in one stretch, so a theme's mood can turn to threat and
// settle back to calm.
func TestSimulationIncidents(t *testing.T) {
	s := &Simulation{}
	var on, stretches int
	was := false
	for i := 0; i < 20*60; i++ {
		_, m, _ := s.Step()
		v, ok := m["incidents"]
		if !ok || (v != 0 && v != 1) {
			t.Fatalf("at %ds incidents is %v (present %v), want 0 or 1", i, v, ok)
		}
		now := v == 1
		if now {
			on++
		}
		if now && !was {
			stretches++
		}
		was = now
	}
	if on < 200 || on > 280 {
		t.Errorf("incidents was on for %ds of 20 minutes, want about 240", on)
	}
	if stretches != 1 {
		t.Errorf("incidents came on %d times in 20 minutes, want once", stretches)
	}
}
