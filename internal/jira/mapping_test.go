package jira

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
	m, err := mapping.Load(os.DirFS("../.."), "mappings/jira.yaml")
	if err != nil {
		t.Fatalf("mapping.Load(jira.yaml) = %v, want nil", err)
	}
	for _, e := range mapping.Validate(m) {
		t.Errorf("mapping.Validate(jira.yaml): %v", e)
	}
	if len(m.Inputs) == 0 {
		t.Errorf("jira.yaml binds %d inputs, want some", len(m.Inputs))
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

// The mapping binds the forest's village one event to one sound: no
// smoothing and no normalise, so a rate of events a second is the
// sound's rate.
func TestMappingBindsVillage(t *testing.T) {
	m, err := mapping.Load(os.DirFS("../.."), "mappings/jira.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, metric := range map[string]string{
		"tickets_new":       "issues_created",
		"tickets_moved":     "issues_transitioned",
		"tickets_commented": "issues_commented",
		"tickets_resolved":  "issues_resolved",
		"sla_breaches":      "sla_breached",
	} {
		in, ok := m.Inputs[name]
		switch {
		case !ok:
			t.Errorf("jira.yaml doesn't bind %s", name)
		case !slices.Equal(in.MetricNames(), []string{metric}):
			t.Errorf("%s binds %v, want %s", name, in.MetricNames(), metric)
		case in.Smoothing > 1 || in.Normalise != nil:
			t.Errorf("%s has smoothing %v and normalise %v, want neither", name, in.Smoothing, in.Normalise)
		}
	}
}

// Every name in Metrics is described in the package doc.
func TestMetricsAreDocumented(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "jira.go", nil, parser.ParseComments|parser.PackageClauseOnly)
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
	st := seeded()
	var got []string
	for k := range st.snapshot(t0, 1) {
		got = append(got, k)
	}
	slices.Sort(got)
	want := slices.Sorted(slices.Values(Metrics))
	if !slices.Equal(got, want) {
		t.Errorf("a tick holds %q, Metrics is %q", got, want)
	}
}
