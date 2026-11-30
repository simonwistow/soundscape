package theme

import (
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
)

// observingOutput records the inputs it's shown, and drops events.
type observingOutput struct {
	times  []time.Time
	inputs []map[string]float64
}

func (o *observingOutput) Send(event.Event) error { return nil }
func (o *observingOutput) OnInputs(t time.Time, in map[string]float64) {
	o.times = append(o.times, t)
	o.inputs = append(o.inputs, in)
}

func TestObserverSeesInputsAndWeatherEachTick(t *testing.T) {
	obs := &observingOutput{}
	engine := NewEngineWithSeed(stormTheme(0), obs, 1)
	for i := 0; i < 3; i++ {
		engine.Process(int64(1000+i), map[string]float64{"trouble": 1, "flow": 1.5})
	}
	if len(obs.inputs) != 3 {
		t.Fatalf("observed %d ticks, want 3", len(obs.inputs))
	}
	if !obs.times[2].Equal(time.Unix(1002, 0)) {
		t.Errorf("third tick at %v, want %v", obs.times[2], time.Unix(1002, 0))
	}
	last := obs.inputs[2]
	if last["trouble"] != 1 {
		t.Errorf("trouble = %v, want 1", last["trouble"])
	}
	if last["flow"] != 1 {
		t.Errorf("flow = %v, want it clamped to 1", last["flow"])
	}
	storm, ok := last["storm"]
	if !ok || storm <= 0 || storm >= 1 {
		t.Errorf("storm = %v (present %v), want it building between 0 and 1", storm, ok)
	}
}

func TestObserverGetsItsOwnCopy(t *testing.T) {
	obs := &observingOutput{}
	engine := NewEngineWithSeed(Theme{Name: "plain"}, obs, 1)
	in := map[string]float64{"activity": 0.5}
	engine.Process(1000, in)
	obs.inputs[0]["activity"] = 0.9
	if in["activity"] != 0.5 {
		t.Errorf("the observer's map is the caller's: activity became %v", in["activity"])
	}
}
