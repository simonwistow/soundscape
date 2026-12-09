package github

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
)

// The default mapping loads, validates, and binds only metrics the source
// emits.
func TestMappingLoadsAndValidates(t *testing.T) {
	m, err := mapping.Load(os.DirFS("../.."), "mappings/github.yaml")
	if err != nil {
		t.Fatalf("mapping.Load(github.yaml) = %v, want nil", err)
	}
	for _, e := range mapping.Validate(m) {
		t.Errorf("mapping.Validate(github.yaml): %v", e)
	}
	for _, name := range []string{"activity", "flow", "trouble", "quirks"} {
		if _, ok := m.Inputs[name]; !ok {
			t.Errorf("github.yaml doesn't bind %s", name)
		}
	}
	for name, in := range m.Inputs {
		for _, metric := range in.MetricNames() {
			// A run adds fresh to a polled source's ticks (source.Watch).
			if !slices.Contains(Metrics, metric) && metric != source.FreshMetric {
				t.Errorf("input %s binds metric %q, want one of %v", name, metric, Metrics)
			}
		}
	}
}

// The mapping binds the forest's industry: the builds running set the
// machinery's level, each finished run is one sound, and any red branch
// sounds the buzzer.
func TestMappingBindsIndustry(t *testing.T) {
	m, err := mapping.Load(os.DirFS("../.."), "mappings/github.yaml")
	if err != nil {
		t.Fatal(err)
	}
	running, ok := m.Inputs["builds_running"]
	switch {
	case !ok:
		t.Error("github.yaml doesn't bind builds_running")
	case !slices.Equal(slices.Sorted(slices.Values(running.MetricNames())), []string{"runs_in_progress", "runs_queued"}) || running.Combine != "sum":
		t.Errorf("builds_running binds %v by %q, want the sum of runs_in_progress and runs_queued", running.MetricNames(), running.Combine)
	case running.Normalise == nil:
		t.Error("builds_running has no normalise, want a count of builds scaled to 0..1")
	}
	for name, metric := range map[string]string{
		"builds_passed": "runs_succeeded",
		"builds_failed": "runs_failed",
		"main_red":      "branches_red",
	} {
		in, ok := m.Inputs[name]
		switch {
		case !ok:
			t.Errorf("github.yaml doesn't bind %s", name)
		case !slices.Equal(in.MetricNames(), []string{metric}):
			t.Errorf("%s binds %v, want %s", name, in.MetricNames(), metric)
		case in.Smoothing > 1 || in.Normalise != nil:
			t.Errorf("%s has smoothing %v and normalise %v, want neither", name, in.Smoothing, in.Normalise)
		}
	}
}

// Every name in Metrics is described in the package doc.
func TestMetricsAreDocumented(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "github.go", nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		t.Fatal(err)
	}
	doc := f.Doc.Text()
	for _, name := range Metrics {
		if !strings.Contains(doc, "\t"+name+" ") {
			t.Errorf("metric %q is not in the package doc", name)
		}
	}
}

// Metrics is exactly what a tick holds.
func TestMetricsMatchSnapshot(t *testing.T) {
	st := newState()
	got := []string{}
	for k := range st.snapshot(t0, 1) {
		got = append(got, k)
	}
	sort.Strings(got)
	want := slices.Clone(Metrics)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("a tick holds %q, Metrics is %q", got, want)
	}
}
