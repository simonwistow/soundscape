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
			if !slices.Contains(Metrics, metric) {
				t.Errorf("input %s binds metric %q, want one of %v", name, metric, Metrics)
			}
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
