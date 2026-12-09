package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/theme"
)

// The parts register their kinds only if main imports them (plugins.go).
func TestEverySourceAndOutputIsRegistered(t *testing.T) {
	if got, want := source.Kinds(), []string{"betterstack", "fastly", "file", "github", "jira", "prometheus", "sentry", "simulate", "wikipedia"}; !slices.Equal(got, want) {
		t.Errorf("--source kinds are %q, want %q", got, want)
	}
	want := []string{"console", "file", "lights", "midi", "midi-file", "midi-virtual", "osc", "speakers", "stream", "telemetry"}
	if got := output.Kinds(); !slices.Equal(got, want) {
		t.Errorf("--output kinds are %q, want %q", got, want)
	}
}

// Without --mappings, a source uses the mapping named after it, except a
// recording, whose format says.
func TestMappingForSource(t *testing.T) {
	for _, tc := range []struct{ source, mapping, err string }{
		{"simulate", "simulate", ""},
		{"wikipedia:wikis=enwiki", "wikipedia", ""},
		{"file:access.log,format=apache", "apache", ""},
		{"file:capture.pcap", "pcap", ""},
		{"file:monday.csv", "", "say whose metrics the file holds with --mappings"},
		{"sentry:myorg", "sentry", ""},
		{"sentry", "sentry", ""},
		{"jira:example.atlassian.net,projects=OPS", "jira", ""},
	} {
		spec, err := source.ParseSpec(tc.source)
		if err != nil {
			t.Fatal(err)
		}
		name, err := source.MappingFor(spec)
		switch {
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("MappingFor(%s): error %v, want %q", tc.source, err, tc.err)
		case tc.err == "" && (err != nil || name != tc.mapping):
			t.Errorf("MappingFor(%s) = %q, %v; want %q", tc.source, name, err, tc.mapping)
		}
	}
}

// A run that only records telemetry prints no events, and its ticks reach
// the recording.
func TestTelemetryOnlyRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	specs, err := output.ParseSpecs([]string{"telemetry:" + path})
	if err != nil {
		t.Fatal(err)
	}
	outs, err := buildOutput(theme.Theme{Name: "t"}, specs, outputOptions{clock: clock.Real{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := outs.events.(output.Discard); !ok {
		t.Errorf("events go to %T, want output.Discard", outs.events)
	}
	outs.tick(1000, map[string]float64{"requests": 3})
	outs.close()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"requests":3`) {
		t.Errorf("recording holds %q", b)
	}
}

// A source that runs queries read them when it opened, so a mapping
// reload can't change them; one that reads metrics can.
func TestMappingReloadKeepsQueries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.yaml")
	write := func(field, value string) {
		t.Helper()
		yaml := "inputs:\n  activity:\n    " + field + ": " + value + "\n"
		if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		kind, field string
		wantErr     bool
	}{
		{"prometheus", "query", true},
		{"simulate", "metric", false},
	} {
		write(tc.field, "before")
		f := assets.File{FS: assets.Disk{}, Path: path}
		sources := []source.Named{{Name: tc.kind, Spec: source.Spec{Kind: tc.kind}}}
		m, err := loadMapping(f, sources)
		if err != nil {
			t.Fatal(err)
		}
		r := &reloader{mappingFile: f, sources: sources, conditioner: mapping.NewConditioner(m), mapping: m}
		write(tc.field, "after")
		err = r.reloadMapping()
		if gotErr := err != nil && strings.Contains(err.Error(), "restart"); gotErr != tc.wantErr {
			t.Errorf("%s: reloading a changed %s: %v", tc.kind, tc.field, err)
		}
	}
}

// FASTLY_SERVICE_ID picks fastly when --source doesn't say. A build
// without fastly ignores it, which CI's minimal build checks.
func TestDefaultSource(t *testing.T) {
	if got := defaultSource("SID"); got != "fastly" {
		t.Errorf("defaultSource(SID) = %q, want fastly", got)
	}
	if got := defaultSource(""); got != "simulate" {
		t.Errorf("defaultSource(\"\") = %q, want simulate", got)
	}
}

// sentry's organisation is optional, so name= mustn't be taken for it.
func TestNamedSourceKeepsTarget(t *testing.T) {
	for in, org := range map[string]string{"sentry:name=prod": "", "sentry:acme,name=prod": "acme"} {
		named, err := source.ParseSpecs([]string{in})
		if err != nil {
			t.Fatal(err)
		}
		if got := named[0]; got.Name != "prod" || got.Spec.Target != org || len(got.Spec.Options) != 0 {
			t.Errorf("ParseSpecs(%s) = %+v, want name prod and org %q", in, got, org)
		}
	}
}
