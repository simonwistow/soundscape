package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
)

// writeMapping writes a mapping whose one input reads metric, and returns
// its path.
func writeMapping(t *testing.T, path, metric string) string {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "m.yaml")
	}
	yaml := "inputs:\n  activity:\n    metric: " + metric + "\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// One source works as it always has. The default mappings are found on
// disk, from the repository's root.
func TestPickSourcesOne(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	named, f, err := pickSources([]string{"wikipedia:wikis=enwiki"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(named) != 1 || named[0].Name != "wikipedia" || named[0].Spec.String() != "wikipedia:wikis=enwiki" {
		t.Errorf("sources = %+v, want wikipedia:wikis=enwiki", named)
	}
	if !strings.HasSuffix(f.Path, "wikipedia.yaml") {
		t.Errorf("mapping = %s, want wikipedia's", f)
	}

	path := writeMapping(t, "", "requests")
	named, f, err = pickSources([]string{"file:x.jsonl"}, path)
	if err != nil || len(named) != 1 || named[0].Spec.Target != "x.jsonl" || f.Path != path {
		t.Errorf("pickSources(file, --mappings) = %+v, %s, %v", named, f, err)
	}
	if _, _, err := pickSources([]string{"file:x.jsonl"}, ""); err == nil || !strings.Contains(err.Error(), "--mappings") {
		t.Errorf("pickSources(file) without --mappings: %v", err)
	}
}

func TestPickSourcesNone(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	t.Setenv("FASTLY_SERVICE_ID", "")
	named, f, err := pickSources(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(named) != 1 || named[0].Spec.Kind != "simulate" || !strings.HasSuffix(f.Path, "simulate.yaml") {
		t.Errorf("pickSources() = %+v, %s; want simulate", named, f)
	}
}

func TestPickSourcesSeveralNeedMappings(t *testing.T) {
	_, _, err := pickSources([]string{"simulate", "wikipedia"}, "")
	if err == nil || !strings.Contains(err.Error(), "--mappings") {
		t.Errorf("pickSources(several) without --mappings: %v", err)
	}
}

func TestPickSourcesSeveral(t *testing.T) {
	path := writeMapping(t, "", "simulate.requests")
	named, f, err := pickSources([]string{"simulate", "file:x.jsonl,name=rec"}, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(named) != 2 || named[0].Name != "simulate" || named[1].Name != "rec" || f.Path != path {
		t.Errorf("pickSources = %+v, %s", named, f)
	}
	if _, _, err := pickSources([]string{"simulate", "simulate"}, path); err == nil || !strings.Contains(err.Error(), "name=") {
		t.Errorf("two simulate sources without names: %v", err)
	}
}

func TestPickSourcesRejectsQuerySources(t *testing.T) {
	path := writeMapping(t, "", "simulate.requests")
	_, _, err := pickSources([]string{"prometheus:http://localhost:9090", "simulate"}, path)
	if err == nil || !strings.Contains(err.Error(), "prometheus") {
		t.Errorf("prometheus with another source: %v", err)
	}
}

func TestCheckToken(t *testing.T) {
	for _, tc := range []struct {
		token   string
		sources int
		wantErr bool
	}{
		{"", 1, false}, {"t", 1, false}, {"", 2, false}, {"t", 2, true},
	} {
		err := checkToken(tc.token, tc.sources)
		if (err != nil) != tc.wantErr {
			t.Errorf("checkToken(%q, %d) = %v", tc.token, tc.sources, err)
		}
		if err != nil && !strings.Contains(err.Error(), "SENTRY_AUTH_TOKEN") {
			t.Errorf("checkToken's error doesn't say where tokens come from: %v", err)
		}
	}
}

func several(t *testing.T) []source.Named {
	t.Helper()
	named, err := source.ParseSpecs([]string{"simulate", "file:x.jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	return named
}

func TestLoadMappingSeveral(t *testing.T) {
	f := assets.File{FS: assets.Disk{}, Path: writeMapping(t, "", "requests")}
	if _, err := loadMapping(f, several(t)); err == nil || !strings.Contains(err.Error(), "no source prefix") {
		t.Errorf("an unprefixed metric with several sources: %v", err)
	}
	f = assets.File{FS: assets.Disk{}, Path: writeMapping(t, "", "simulate.requests")}
	if _, err := loadMapping(f, several(t)); err != nil {
		t.Errorf("a prefixed metric with several sources: %v", err)
	}
}

func TestReloadMappingSeveral(t *testing.T) {
	path := writeMapping(t, "", "file.requests")
	f := assets.File{FS: assets.Disk{}, Path: path}
	m, err := loadMapping(f, several(t))
	if err != nil {
		t.Fatal(err)
	}
	r := &reloader{mappingFile: f, sources: several(t), conditioner: mapping.NewConditioner(m), mapping: m}
	writeMapping(t, path, "requests")
	if err := r.reloadMapping(); err == nil || !strings.Contains(err.Error(), "keeping previous mapping") {
		t.Errorf("reloading an unprefixed mapping: %v", err)
	}
	if got := r.mapping.Inputs["activity"].Metric; got != "file.requests" {
		t.Errorf("the mapping is now %q, want the previous one kept", got)
	}
}

// soundscape validate takes --source more than once, as a run does.
func TestValidateSeveralSources(t *testing.T) {
	dir := t.TempDir()
	themePath := filepath.Join(dir, "theme.yaml")
	theme := "name: t\nsounds:\n  - name: hum\n    type: continuous\n    input: activity\n    channel: 1\n    controller: 1\n"
	if err := os.WriteFile(themePath, []byte(theme), 0o644); err != nil {
		t.Fatal(err)
	}
	path := writeMapping(t, "", "simulate.requests")
	if err := runValidate([]string{"--source", "simulate", "--source", "file:x.jsonl", "--mappings", path, themePath}); err != nil {
		t.Errorf("validate with two sources: %v", err)
	}
	writeMapping(t, path, "requests")
	if err := runValidate([]string{"--source", "simulate", "--source", "file:x.jsonl", "--mappings", path, themePath}); err == nil {
		t.Error("validate with two sources passed an unprefixed mapping")
	}
}
