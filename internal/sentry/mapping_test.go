package sentry

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
)

// The default mapping loads, validates, and binds only metrics the source
// emits.
func TestMappingLoadsAndValidates(t *testing.T) {
	m, err := mapping.Load(os.DirFS("../.."), "mappings/sentry.yaml")
	if err != nil {
		t.Fatalf("mapping.Load(sentry.yaml) = %v, want nil", err)
	}
	for _, e := range mapping.Validate(m) {
		t.Errorf("mapping.Validate(sentry.yaml): %v", e)
	}
	if len(m.Inputs) == 0 {
		t.Errorf("sentry.yaml binds %d inputs, want some", len(m.Inputs))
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

// The mapping binds the forest's production inputs one event to one
// sound: no smoothing and no normalise, so a rate of events a second is
// the sound's rate, and any count of open alerts turns the mood.
func TestMappingBindsForestInputs(t *testing.T) {
	m, err := mapping.Load(os.DirFS("../.."), "mappings/sentry.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"new_issues", "unhandled", "fatal", "regressions", "resolutions", "retries",
		"timeouts", "cron_failures", "outages", "threat", "recovering",
	} {
		in, ok := m.Inputs[name]
		switch {
		case !ok:
			t.Errorf("sentry.yaml doesn't bind %s", name)
		case in.Smoothing > 1 || in.Normalise != nil:
			t.Errorf("%s has smoothing %v and normalise %v, want neither", name, in.Smoothing, in.Normalise)
		}
	}
}

// Every name in Metrics is described in the package doc.
func TestMetricsAreDocumented(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "sentry.go", nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		t.Fatal(err)
	}
	doc := f.Doc.Text()
	levels := []string{"fatal", "error", "warning", "info", "debug"}
	for _, name := range Metrics {
		documented := strings.Contains(doc, "\t"+name+" ")
		// error_events_fatal and its siblings share one line.
		if level, ok := strings.CutPrefix(name, "error_events_"); ok && slices.Contains(levels, level) {
			documented = strings.Contains(doc, "error_events_LEVEL") && strings.Contains(doc, level)
		}
		if !documented {
			t.Errorf("metric %q is not in the package doc", name)
		}
	}
}
