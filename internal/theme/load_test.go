package theme

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/simonwistow/soundscape/internal/assets"
)

func TestLoadResolvesSampleGroupRelativeToThemeFile(t *testing.T) {
	dir := t.TempDir()
	themePath := filepath.Join(dir, "theme.yaml")

	yaml := `
name: test
sounds:
  - name: birds
    type: probabilistic
    output: sample
    input: activity
    rate: {min: 0.1, max: 1}
    sample_group: samples/birds
`
	if err := os.WriteFile(themePath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing theme file: %v", err)
	}

	th, err := Load(assets.Disk{}, themePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := filepath.Join(dir, "samples/birds")
	if got := th.Sounds[0].SampleGroup; got != want {
		t.Fatalf("SampleGroup = %q, want %q", got, want)
	}
}

func TestLoadLeavesAbsoluteSampleGroupUnchanged(t *testing.T) {
	dir := t.TempDir()
	themePath := filepath.Join(dir, "theme.yaml")

	yaml := `
name: test
sounds:
  - name: birds
    type: probabilistic
    output: sample
    input: activity
    rate: {min: 0.1, max: 1}
    sample_group: /abs/path/birds
`
	if err := os.WriteFile(themePath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing theme file: %v", err)
	}

	th, err := Load(assets.Disk{}, themePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := th.Sounds[0].SampleGroup; got != "/abs/path/birds" {
		t.Fatalf("SampleGroup = %q, want unchanged absolute path", got)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	themePath := filepath.Join(dir, "theme.yaml")

	// The pre-mapping theme format: sources/metric now live in a mapping.
	yaml := `
name: test
sources:
  - name: requests
    metric: requests
sounds: []
`
	if err := os.WriteFile(themePath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing theme file: %v", err)
	}

	if _, err := Load(assets.Disk{}, themePath); err == nil {
		t.Fatal("expected an error for the unknown sources field")
	}
}

func TestLoadMood(t *testing.T) {
	dir := t.TempDir()
	themePath := filepath.Join(dir, "theme.yaml")
	yaml := `
name: test
mood:
  threat: threat
  recovering: recovering
  threshold: 0.5
  confirm: 15
  hold: 60
  settle: 180
  crossfade: 8
sounds: []
`
	if err := os.WriteFile(themePath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := Load(assets.Disk{}, themePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Mood{Threat: "threat", Recovering: "recovering", Threshold: 0.5, Confirm: 15, Hold: 60, Settle: 180, Crossfade: 8}
	if th.Mood == nil || *th.Mood != want {
		t.Fatalf("Mood = %+v, want %+v", th.Mood, want)
	}

	if err := os.WriteFile(themePath, []byte("name: test\nmood: { threat: threat, confim: 15 }\nsounds: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(assets.Disk{}, themePath); err == nil {
		t.Fatal("expected an error for the misspelt confirm")
	}
}

func TestLoadOptionalInputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "theme.yaml")
	yaml := `
name: test
optional_inputs: [fatal]
sounds:
  - name: raven
    type: continuous
    input: fatal
`
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := Load(assets.Disk{}, path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(th.OptionalInputs) != 1 || th.OptionalInputs[0] != "fatal" {
		t.Errorf("OptionalInputs = %v, want [fatal]", th.OptionalInputs)
	}
}
