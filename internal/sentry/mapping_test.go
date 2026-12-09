package sentry

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/mapping"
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
		if !slices.Contains(Metrics, in.Metric) {
			t.Errorf("input %s binds metric %q, want one of %v", name, in.Metric, Metrics)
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
