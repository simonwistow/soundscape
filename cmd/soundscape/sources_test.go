package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/betterstack"
	"github.com/simonwistow/soundscape/internal/github"
	"github.com/simonwistow/soundscape/internal/jira"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/sentry"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/theme"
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

// optionalTheme writes a theme with a required input, activity, and an
// optional one, fatal, and returns its path.
func optionalTheme(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "theme.yaml")
	theme := "name: t\noptional_inputs: [fatal]\nsounds:\n" +
		"  - name: hum\n    type: continuous\n    input: activity\n    channel: 1\n    controller: 1\n" +
		"  - name: raven\n    type: continuous\n    input: fatal\n    channel: 1\n    controller: 2\n"
	if err := os.WriteFile(path, []byte(theme), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A mapping may leave a theme's optional inputs unbound, but not its
// required ones.
func TestValidateOptionalInputs(t *testing.T) {
	themePath := optionalTheme(t)
	path := writeMapping(t, "", "requests")
	if err := runValidate([]string{"--mappings", path, themePath}); err != nil {
		t.Errorf("validate with an optional input unbound: %v", err)
	}
	m := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(m, []byte("inputs:\n  fatal:\n    metric: requests\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runValidate([]string{"--mappings", m, themePath}); err == nil {
		t.Error("validate passed with a required input unbound")
	}
}

func TestWarnUnboundNamesOnlyRequiredInputs(t *testing.T) {
	th, err := theme.Load(assets.Disk{}, optionalTheme(t))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	warnUnbound(mapping.Mapping{Inputs: map[string]mapping.Input{"activity": {Metric: "x"}}}, th)
	if buf.Len() != 0 {
		t.Errorf("warned about an optional input: %s", buf.String())
	}
	warnUnbound(mapping.Mapping{Inputs: map[string]mapping.Input{"fatal": {Metric: "x"}}}, th)
	if got := buf.String(); !strings.Contains(got, "activity") || strings.Contains(got, "fatal") {
		t.Errorf("warning = %q, want activity and not fatal", got)
	}
}

// layerInputs are the forest's inputs for Jira's village and the CI
// industry, which mappings without those sources leave unbound.
var layerInputs = []string{
	"tickets_new", "tickets_moved", "tickets_commented", "tickets_resolved", "sla_breaches",
	"builds_running", "builds_passed", "builds_failed", "main_red",
}

// mappings/incidents.yaml plays sentry and betterstack together, and
// binds every input the forest has but its village's and industry's.
func TestIncidentsMapping(t *testing.T) {
	repo := os.DirFS(filepath.Join("..", ".."))
	m, err := mapping.Load(repo, "mappings/incidents.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range mapping.Validate(m) {
		t.Errorf("incidents.yaml: %v", e)
	}
	for _, e := range mapping.CheckSources(m, []string{"sentry", "betterstack"}) {
		t.Errorf("incidents.yaml: %v", e)
	}
	emits := map[string][]string{"sentry": sentry.Metrics, "betterstack": betterstack.Metrics}
	for name, in := range m.Inputs {
		for _, metric := range in.MetricNames() {
			kind, bare, _ := strings.Cut(metric, ".")
			if !slices.Contains(emits[kind], bare) && bare != source.FreshMetric {
				t.Errorf("%s binds %s, which the %s source doesn't emit", name, metric, kind)
			}
		}
	}
	forest, err := theme.Load(repo, "themes/forest/theme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(theme.Inputs(forest), func(in string) bool { return slices.Contains(layerInputs, in) })
	if missing := mapping.Unbound(m, want); len(missing) > 0 {
		t.Errorf("incidents.yaml leaves the forest's %v unbound", missing)
	}
}

// mappings/all.yaml plays sentry, betterstack, jira and github together,
// and binds every input the forest has.
func TestAllMapping(t *testing.T) {
	repo := os.DirFS(filepath.Join("..", ".."))
	m, err := mapping.Load(repo, "mappings/all.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range mapping.Validate(m) {
		t.Errorf("all.yaml: %v", e)
	}
	for _, e := range mapping.CheckSources(m, []string{"sentry", "betterstack", "jira", "github"}) {
		t.Errorf("all.yaml: %v", e)
	}
	emits := map[string][]string{
		"sentry": sentry.Metrics, "betterstack": betterstack.Metrics,
		"jira": jira.Metrics, "github": github.Metrics,
	}
	for name, in := range m.Inputs {
		for _, metric := range in.MetricNames() {
			kind, bare, _ := strings.Cut(metric, ".")
			if !slices.Contains(emits[kind], bare) && bare != source.FreshMetric {
				t.Errorf("%s binds %s, which the %s source doesn't emit", name, metric, kind)
			}
		}
	}
	forest, err := theme.Load(repo, "themes/forest/theme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if missing := mapping.Unbound(m, theme.Inputs(forest)); len(missing) > 0 {
		t.Errorf("all.yaml leaves the forest's %v unbound", missing)
	}
}
