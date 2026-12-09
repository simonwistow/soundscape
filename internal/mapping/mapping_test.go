package mapping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    Mapping
		want string // substring of an expected error; "" means valid
	}{
		{"metric", Mapping{Inputs: map[string]Input{"activity": {Metric: "requests"}}}, ""},
		{"query", Mapping{Inputs: map[string]Input{"activity": {Query: "up"}}}, ""},
		{"no inputs", Mapping{}, "no inputs"},
		{"neither", Mapping{Inputs: map[string]Input{"a": {}}}, "no metric"},
		{"both", Mapping{Inputs: map[string]Input{"a": {Metric: "x", Query: "up"}}}, "both a metric and a query"},
		{"inverted range", Mapping{Inputs: map[string]Input{"a": {Metric: "x", Normalise: &Range{Min: 5, Max: 1}}}}, "invalid normalise range"},
	} {
		expect(t, tc.name, Validate(tc.m), tc.want)
	}
}

func TestCheckSource(t *testing.T) {
	metrics := Mapping{Inputs: map[string]Input{"a": {Metric: "requests"}}}
	queries := Mapping{Inputs: map[string]Input{"a": {Query: "up"}}}
	kind := func(name string, reads source.Reads) source.Kind {
		return source.Kind{Kind: spec.Kind{Name: name}, Reads: reads}
	}
	fastly, prometheus, file := kind("fastly", source.Metrics), kind("prometheus", source.Queries), kind("file", source.MetricsOrQueries)
	for _, tc := range []struct {
		name string
		m    Mapping
		kind source.Kind
		want string
	}{
		{"fastly metrics", metrics, fastly, ""},
		{"fastly queries", queries, fastly, "the fastly source needs a metric, not a query"},
		{"prometheus queries", queries, prometheus, ""},
		{"prometheus metrics", metrics, prometheus, "the prometheus source needs a query"},
		{"file metrics", metrics, file, ""},
		// A recording of a Prometheus run, under its inputs' names.
		{"file queries", queries, file, ""},
	} {
		expect(t, tc.name, CheckSource(tc.m, tc.kind), tc.want)
	}
}

func expect(t *testing.T, name string, errs []error, want string) {
	t.Helper()
	if want == "" {
		if len(errs) != 0 {
			t.Errorf("%s: unexpected errors %v", name, errs)
		}
		return
	}
	for _, e := range errs {
		if strings.Contains(e.Error(), want) {
			return
		}
	}
	t.Errorf("%s: expected an error containing %q, got %v", name, want, errs)
}

func TestLoadRejectsASource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.yaml")
	os.WriteFile(path, []byte("source: fastly\ninputs:\n  a: { metric: x }\n"), 0o644)
	if _, err := Load(assets.Disk{}, path); err == nil || !strings.Contains(err.Error(), "pick the source with --source") {
		t.Errorf("Load of a mapping with a source: %v", err)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "typo.yaml")
	os.WriteFile(path, []byte("inputs:\n  a: { metric: x, smoothnig: 3 }\n"), 0o644)
	if _, err := Load(assets.Disk{}, path); err == nil || !strings.Contains(err.Error(), "smoothnig") {
		t.Errorf("Load of a misspelt key: %v", err)
	}
}

func TestUnbound(t *testing.T) {
	m := Mapping{Inputs: map[string]Input{"activity": {}, "flow": {}}}
	got := Unbound(m, []string{"activity", "trouble", "flow", "quirks"})
	if strings.Join(got, ",") != "trouble,quirks" {
		t.Fatalf("Unbound = %v, want [trouble quirks]", got)
	}
}

func TestConditionerNormalisesAndSmooths(t *testing.T) {
	c := NewConditioner(Mapping{Inputs: map[string]Input{
		"activity": {Metric: "requests", Normalise: &Range{Min: 0, Max: 1000}},
		"slow":     {Metric: "requests", Smoothing: 10},
	}})

	first := c.Apply(map[string]float64{"requests": 1000})
	if first["activity"] != 1 {
		t.Errorf("activity = %v, want 1 at the top of its range", first["activity"])
	}

	second := c.Apply(map[string]float64{"requests": 0})
	if second["activity"] != 0 {
		t.Errorf("activity = %v, want 0 with no smoothing", second["activity"])
	}
	if second["slow"] != 900 { // 1000 + (0-1000)/10, un-normalised
		t.Errorf("slow = %v, want 900", second["slow"])
	}
}

func TestConditionerPrometheusKeysByInputName(t *testing.T) {
	c := NewConditioner(Mapping{Inputs: map[string]Input{
		"activity": {Query: "sum(rate(x[1m]))"},
	}})
	if got := c.Apply(map[string]float64{"activity": 42})["activity"]; got != 42 {
		t.Fatalf("activity = %v, want 42", got)
	}
}

func TestConditionerReloadPreservesSmoothing(t *testing.T) {
	m := Mapping{Inputs: map[string]Input{"slow": {Metric: "x", Smoothing: 10}}}
	c := NewConditioner(m)
	c.Apply(map[string]float64{"x": 1000})
	c.Apply(map[string]float64{"x": 0}) // 900

	c.Reload(m)
	if got := c.Apply(map[string]float64{"x": 0})["slow"]; got != 810 {
		t.Errorf("slow = %v after reload, want 810 (running value kept)", got)
	}

	// Changing the smoothing itself starts afresh with the new constant.
	m.Inputs = map[string]Input{"slow": {Metric: "x", Smoothing: 2}}
	c.Reload(m)
	if got := c.Apply(map[string]float64{"x": 0})["slow"]; got != 0 {
		t.Errorf("slow = %v after changing smoothing, want a fresh smoother (0)", got)
	}
}

// Every mapping shipped in mappings/ should load and validate.
func TestShippedMappingsValidate(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", assets.MappingsDir, "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no mappings found: %v", err)
	}
	for _, p := range paths {
		m, err := Load(assets.Disk{}, p)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		for _, e := range Validate(m) {
			t.Errorf("%s: %v", p, e)
		}
	}
}

func TestLoadMetricsList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.yaml")
	os.WriteFile(path, []byte("inputs:\n  threat:\n    metrics: [a, b]\n    combine: max\n"), 0o644)
	m, err := Load(assets.Disk{}, path)
	if err != nil {
		t.Fatal(err)
	}
	if in := m.Inputs["threat"]; strings.Join(in.Metrics, ",") != "a,b" || in.Combine != "max" {
		t.Errorf("threat = %+v, want metrics a, b combined by max", in)
	}
	if errs := Validate(m); len(errs) != 0 {
		t.Errorf("Validate: %v", errs)
	}
}

func TestValidateCombine(t *testing.T) {
	in := func(i Input) Mapping { return Mapping{Inputs: map[string]Input{"a": i}} }
	for _, tc := range []struct {
		name string
		m    Mapping
		want string
	}{
		{"metric and metrics", in(Input{Metric: "x", Metrics: []string{"y"}, Combine: "max"}), "both a metric and metrics"},
		{"metrics and query", in(Input{Metrics: []string{"y"}, Combine: "max", Query: "up"}), "both metrics and a query"},
		{"no combine", in(Input{Metrics: []string{"x", "y"}}), "metrics need a combine: max, sum or mean"},
		{"unknown combine", in(Input{Metrics: []string{"x", "y"}, Combine: "avg"}), `combine "avg": want max, sum or mean`},
		{"combine alone", in(Input{Metric: "x", Combine: "max"}), "combine is for metrics"},
		{"empty entry", in(Input{Metrics: []string{"x", ""}, Combine: "sum"}), "metrics has an empty entry"},
		{"duplicate", in(Input{Metrics: []string{"x", "x"}, Combine: "sum"}), "metrics lists x twice"},
		{"neither", in(Input{}), "input has no metric, metrics or (for prometheus) query"},
		{"one entry", in(Input{Metrics: []string{"x"}, Combine: "max"}), ""},
		{"sum", in(Input{Metrics: []string{"x", "y"}, Combine: "sum"}), ""},
		{"mean", in(Input{Metrics: []string{"x", "y"}, Combine: "mean"}), ""},
	} {
		expect(t, tc.name, Validate(tc.m), tc.want)
	}
}

func TestConditionerCombines(t *testing.T) {
	c := NewConditioner(Mapping{Inputs: map[string]Input{
		"most":   {Metrics: []string{"a", "b"}, Combine: "max"},
		"total":  {Metrics: []string{"a", "b"}, Combine: "sum"},
		"slow":   {Metrics: []string{"a", "b"}, Combine: "sum", Smoothing: 10},
		"absent": {Metrics: []string{"a", "missing"}, Combine: "sum"},
	}})
	got := c.Apply(map[string]float64{"a": 1, "b": 3})
	for name, want := range map[string]float64{"most": 3, "total": 4, "slow": 4, "absent": 1} {
		if got[name] != want {
			t.Errorf("%s = %v, want %v", name, got[name], want)
		}
	}
	// Combined first, then smoothed: 4 + (0-4)/10.
	if got := c.Apply(map[string]float64{})["slow"]; got != 3.6 {
		t.Errorf("slow = %v, want 3.6", got)
	}
}

// combine: mean averages the metrics a tick has, leaving out any it
// doesn't, as a source that hasn't reported yet: so it's the share of
// the sources that have reported that are fresh.
func TestConditionerMeans(t *testing.T) {
	c := NewConditioner(Mapping{Inputs: map[string]Input{
		"fresh": {Metrics: []string{"a.fresh", "b.fresh", "c.fresh", "d.fresh"}, Combine: "mean"},
	}})
	for _, tc := range []struct {
		raw  map[string]float64
		want float64
	}{
		{map[string]float64{"a.fresh": 1, "b.fresh": 1, "c.fresh": 1, "d.fresh": 1}, 1},
		{map[string]float64{"a.fresh": 1, "b.fresh": 0, "c.fresh": 1, "d.fresh": 1}, 0.75},
		{map[string]float64{"a.fresh": 1}, 1},
		{map[string]float64{"a.fresh": 0, "b.fresh": 0}, 0},
		{map[string]float64{}, 0},
	} {
		if got := c.Apply(tc.raw)["fresh"]; got != tc.want {
			t.Errorf("fresh = %v from %v, want %v", got, tc.raw, tc.want)
		}
	}
}

// Only an input with neither metric nor metrics reads its own name, as
// prometheus results do.
func TestConditionerCombineIgnoresInputName(t *testing.T) {
	c := NewConditioner(Mapping{Inputs: map[string]Input{
		"threat": {Metrics: []string{"a", "b"}, Combine: "max"},
	}})
	if got := c.Apply(map[string]float64{"threat": 9})["threat"]; got != 0 {
		t.Errorf("threat = %v, want 0", got)
	}
}

func TestCheckSourceRejectsMetricsForQueries(t *testing.T) {
	m := Mapping{Inputs: map[string]Input{"a": {Metrics: []string{"x"}, Combine: "max"}}}
	prometheus := source.Kind{Kind: spec.Kind{Name: "prometheus"}, Reads: source.Queries}
	expect(t, "prometheus metrics list", CheckSource(m, prometheus), "the prometheus source needs a query, not metrics")
}

func TestInputMetricNames(t *testing.T) {
	for _, tc := range []struct {
		in   Input
		want string
	}{
		{Input{Metric: "x"}, "x"},
		{Input{Metrics: []string{"x", "y"}, Combine: "max"}, "x,y"},
		{Input{Query: "up"}, ""},
	} {
		if got := strings.Join(tc.in.MetricNames(), ","); got != tc.want {
			t.Errorf("%+v.MetricNames() = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCheckSources(t *testing.T) {
	names := []string{"sentry", "betterstack"}
	in := func(i Input) Mapping { return Mapping{Inputs: map[string]Input{"activity": i}} }
	for _, tc := range []struct {
		name string
		m    Mapping
		want string
	}{
		{"prefixed", in(Input{Metric: "sentry.errors"}), ""},
		{"prefixed list", in(Input{Metrics: []string{"sentry.a", "betterstack.b"}, Combine: "max"}), ""},
		{"unprefixed", in(Input{Metric: "errors"}), "activity: metric errors has no source prefix (want one of sentry., betterstack.)"},
		{"unknown prefix", in(Input{Metric: "fastly.requests"}), "metric fastly.requests has no source prefix"},
		{"one bad entry", in(Input{Metrics: []string{"sentry.a", "b"}, Combine: "max"}), "metric b has no source prefix"},
		{"query", in(Input{Query: "up"}), "activity: several sources need metrics, not a query"},
		{"bare prefix", in(Input{Metric: "sentry."}), "metric sentry. has no source prefix"},
	} {
		expect(t, tc.name, CheckSources(tc.m, names), tc.want)
	}
}
