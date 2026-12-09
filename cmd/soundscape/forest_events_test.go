//go:build !nojira && !nosentry && !nobetterstack && !nogithub

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/theme"
)

// Each bundled mapping binds the forest's event sounds only to metrics
// its sources report as events, so no rate is lost when events drive
// them.
func TestBundledMappingsFeedForestEventSoundsOnlyEvents(t *testing.T) {
	repo := os.DirFS(filepath.Join("..", ".."))
	forest, err := theme.Load(repo, "themes/forest/theme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	eventSound := map[string]bool{}
	for _, s := range forest.Sounds {
		if s.Trigger == "events" {
			eventSound[s.Input] = true
		}
	}
	for file, kinds := range map[string][]string{
		"mappings/sentry.yaml":      {"sentry"},
		"mappings/betterstack.yaml": {"betterstack"},
		"mappings/jira.yaml":        {"jira"},
		"mappings/github.yaml":      {"github"},
		"mappings/incidents.yaml":   {"sentry", "betterstack"},
		"mappings/all.yaml":         {"sentry", "betterstack", "jira", "github"},
	} {
		m, err := mapping.Load(repo, file)
		if err != nil {
			t.Fatal(err)
		}
		var named []source.Named
		for _, k := range kinds {
			named = append(named, source.Named{Name: k, Spec: source.Spec{Kind: k}})
		}
		events := eventMetrics(named, source.Lookup)
		checked := 0
		for _, input := range m.InputNames() {
			if !eventSound[input] {
				continue
			}
			checked++
			for _, metric := range m.Inputs[input].MetricNames() {
				if !slices.Contains(events, metric) {
					t.Errorf("%s: %s reads %s, which isn't reported as events", file, input, metric)
				}
			}
		}
		if checked == 0 {
			t.Errorf("%s binds none of the forest's event sounds", file)
		}
	}
}
