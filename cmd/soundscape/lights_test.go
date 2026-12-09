package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/lights"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/theme"
)

type recordingDriver struct{ frames []lights.Frame }

func (d *recordingDriver) Fixtures() []lights.FixtureInfo {
	return []lights.FixtureInfo{{Name: "lamp", Pixels: 1}}
}
func (d *recordingDriver) Apply(_ context.Context, f lights.Frame) error {
	d.frames = append(d.frames, f)
	return nil
}
func (d *recordingDriver) Close() error { return nil }

// One engine drives an event output (OSC) and lights together: the OSC
// listener gets the theme's events, and the lights get its inputs.
func TestLightsAlongsideAnotherOutput(t *testing.T) {
	drv := &recordingDriver{}
	lights.Register("recording", func([]lights.FixtureSpec) (lights.Driver, error) { return drv, nil })

	dir := t.TempDir()
	path := filepath.Join(dir, "l.yaml")
	if err := os.WriteFile(path, []byte(`
fixtures: { lamp: { driver: recording } }
bindings: [ { fixture: lamp, input: trouble, color: "#ff0000" } ]
`), 0o644); err != nil {
		t.Fatal(err)
	}

	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	th := theme.Theme{Name: "t", Sounds: []theme.Sound{{
		Name: "gauge", Type: "continuous", Output: "cc", Input: "activity", MinValue: 0, MaxValue: 1,
	}}}
	var specs []output.Spec
	for _, v := range []string{"osc:" + conn.LocalAddr().String(), "lights:" + path} {
		s, err := output.ParseSpec(v)
		if err != nil {
			t.Fatal(err)
		}
		specs = append(specs, s)
	}
	// The theme doesn't use trouble, but the mapping provides it.
	m := mapping.Mapping{Inputs: map[string]mapping.Input{"activity": {}, "trouble": {}}}
	outs, err := buildOutput(th, specs, outputOptions{mapping: m, clock: clock.Real{}, seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer outs.close()

	engine := theme.NewEngineWithSeed(th, outs.events, 1)
	engine.Process(1000, map[string]float64{"activity": 0.5, "trouble": 0.4})

	if len(drv.frames) != 1 {
		t.Fatalf("lights got %d frames, want 1", len(drv.frames))
	}
	if b := drv.frames[0].Fixtures["lamp"][0].Brightness; b != 0.4 {
		t.Errorf("lamp brightness = %v, want trouble's 0.4", b)
	}
	buf := make([]byte, 1024)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("OSC got nothing: %v", err)
	}
	if !strings.Contains(string(buf[:n]), "gauge") {
		t.Errorf("OSC message %q isn't the gauge's", buf[:n])
	}
}

func TestOfflineOnlyForLightsPreviews(t *testing.T) {
	for v, want := range map[string]bool{
		"lights:l.yaml":              false,
		"lights:l.yaml,preview=true": true,
	} {
		s, _ := output.ParseSpec(v)
		if got := output.Offline([]output.Spec{s}); got != want {
			t.Errorf("output.Offline(%s) = %v, want %v", v, got, want)
		}
	}
}

func TestNamesIncludeMood(t *testing.T) {
	th := theme.Theme{Name: "t", Sounds: []theme.Sound{{
		Name: "bed", Type: "continuous", Output: "cc", Input: "mood_threat", MinValue: 0, MaxValue: 1,
	}}}
	m := mapping.Mapping{Inputs: map[string]mapping.Input{"threat": {}}}

	if n := names(th, m); slices.ContainsFunc(n.Inputs, func(s string) bool { return strings.HasPrefix(s, "mood_") && s != "mood_threat" }) {
		t.Fatalf("without a mood, names offers %v", n.Inputs)
	}

	th.Mood = &theme.Mood{Threat: "threat", Threshold: 0.5, Crossfade: 8}
	n := names(th, m)
	for _, want := range []string{"mood_calm", "mood_threat", "mood_recovering"} {
		if !slices.Contains(n.Inputs, want) {
			t.Errorf("names offers %v, without %s", n.Inputs, want)
		}
	}
	threats := 0
	for _, in := range n.Inputs {
		if in == "threat" {
			threats++
		}
	}
	if threats != 1 {
		t.Errorf("names offers threat %d times in %v, want once", threats, n.Inputs)
	}

	path := filepath.Join(t.TempDir(), "l.yaml")
	if err := os.WriteFile(path, []byte(`
fixtures: { lamp: { driver: recording } }
bindings: [ { fixture: lamp, input: mood_recovering, color: "#ffbf00" } ]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := lights.Load(assets.Disk{}, path)
	if err != nil {
		t.Fatal(err)
	}
	if issues := cfg.Check(n); len(issues) != 0 {
		t.Fatalf("a light on mood_recovering: %v", issues)
	}
}
