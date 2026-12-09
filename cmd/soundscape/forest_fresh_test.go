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

// The forest's music thins and muffles while some data is stale.
func TestForestMoodFollowsFreshness(t *testing.T) {
	repo := os.DirFS(filepath.Join("..", ".."))
	forest, err := theme.Load(repo, "themes/forest/theme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if forest.Mood == nil || forest.Mood.Fresh != "data_fresh" {
		t.Fatalf("the forest's mood doesn't follow data_fresh")
	}
	if !slices.Contains(forest.OptionalInputs, "data_fresh") {
		t.Errorf("data_fresh isn't optional, so simulate would have to bind it")
	}
	for _, s := range forest.Sounds {
		if slices.Contains(theme.MoodInputs, s.Input) && s.Muffle != theme.MoodThin {
			t.Errorf("bed %s muffles by %q, want %s", s.Name, s.Muffle, theme.MoodThin)
		}
	}
}

// Each live mapping binds data_fresh to its sources' fresh metrics: a
// mean over several, the one's own alone. simulate doesn't, so it never
// thins.
func TestMappingsBindDataFresh(t *testing.T) {
	repo := os.DirFS(filepath.Join("..", ".."))
	for file, want := range map[string][]string{
		"all":         {"sentry.fresh", "betterstack.fresh", "jira.fresh", "github.fresh"},
		"incidents":   {"sentry.fresh", "betterstack.fresh"},
		"sentry":      {"fresh"},
		"betterstack": {"fresh"},
		"jira":        {"fresh"},
		"github":      {"fresh"},
		"simulate":    nil,
	} {
		m, err := mapping.Load(repo, "mappings/"+file+".yaml")
		if err != nil {
			t.Fatal(err)
		}
		in, ok := m.Inputs["data_fresh"]
		if want == nil {
			if ok {
				t.Errorf("%s binds data_fresh", file)
			}
			continue
		}
		if !ok {
			t.Errorf("%s doesn't bind data_fresh", file)
			continue
		}
		got := in.MetricNames()
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s binds data_fresh to %v, want %v", file, got, want)
		}
		if len(want) > 1 && in.Combine != "mean" {
			t.Errorf("%s combines data_fresh by %q, want mean", file, in.Combine)
		}
		if in.Smoothing > 1 || in.Normalise != nil {
			t.Errorf("%s smooths or normalises data_fresh; the mood fades it itself", file)
		}
	}
	if source.FreshMetric != "fresh" {
		t.Fatalf("FreshMetric is %q", source.FreshMetric)
	}
}
