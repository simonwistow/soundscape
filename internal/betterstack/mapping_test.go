package betterstack

import (
	"os"
	"slices"
	"testing"

	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
)

// The default mapping loads, validates, and binds only metrics the source
// emits.
func TestMappingLoadsAndValidates(t *testing.T) {
	m, err := mapping.Load(os.DirFS("../.."), "mappings/betterstack.yaml")
	if err != nil {
		t.Fatalf("mapping.Load(betterstack.yaml) = %v, want nil", err)
	}
	for _, e := range mapping.Validate(m) {
		t.Errorf("mapping.Validate(betterstack.yaml): %v", e)
	}
	for name, in := range m.Inputs {
		if len(in.MetricNames()) == 0 {
			t.Errorf("input %s binds no metric", name)
		}
		for _, metric := range in.MetricNames() {
			// A run adds fresh to a polled source's ticks (source.Watch).
			if !slices.Contains(Metrics, metric) && metric != source.FreshMetric {
				t.Errorf("input %s binds metric %q, want one of %v", name, metric, Metrics)
			}
		}
	}
}

// The mapping binds the forest's outages, resolutions and mood one event
// to one sound: no smoothing and no normalise.
func TestMappingBindsForestInputs(t *testing.T) {
	m, err := mapping.Load(os.DirFS("../.."), "mappings/betterstack.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"outages", "resolutions", "threat", "recovering"} {
		in, ok := m.Inputs[name]
		switch {
		case !ok:
			t.Errorf("betterstack.yaml doesn't bind %s", name)
		case in.Smoothing > 1 || in.Normalise != nil:
			t.Errorf("%s has smoothing %v and normalise %v, want neither", name, in.Smoothing, in.Normalise)
		}
	}
}
