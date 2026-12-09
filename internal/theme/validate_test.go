package theme

import (
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/assets"
)

func TestValidateForestThemePasses(t *testing.T) {
	th, err := Load(assets.Disk{}, "../../themes/forest/theme.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if errs := Validate(th); len(errs) != 0 {
		t.Fatalf("expected the real forest theme to validate cleanly, got: %v", errs)
	}
}

func TestValidateMarketThemePasses(t *testing.T) {
	th, err := Load(assets.Disk{}, "../../themes/market/theme.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if errs := Validate(th); len(errs) != 0 {
		t.Fatalf("expected the real market theme to validate cleanly, got: %v", errs)
	}
}

func containsMsg(errs []error, substr string) bool {
	for _, e := range errs {
		if strings.Contains(e.Error(), substr) {
			return true
		}
	}
	return false
}

func TestValidateCatchesMissingInput(t *testing.T) {
	th := Theme{
		Name: "test",
		Sounds: []Sound{
			{Name: "birds", Type: "probabilistic", Rate: &Rate{Min: 0.1, Max: 1}, Notes: []int{60}},
		},
	}
	errs := Validate(th)
	if !containsMsg(errs, "sound has no input") {
		t.Fatalf("expected missing-input error, got: %v", errs)
	}
}

func TestValidateCatchesUnknownBehaviourType(t *testing.T) {
	th := Theme{
		Name: "test",
		Sounds: []Sound{
			{Name: "birds", Type: "spooky", Input: "activity"},
		},
	}
	errs := Validate(th)
	if !containsMsg(errs, "unknown behaviour type") {
		t.Fatalf("expected unknown-behaviour error, got: %v", errs)
	}
}

func TestValidateCatchesInvertedRanges(t *testing.T) {
	th := Theme{
		Name: "test",
		Sounds: []Sound{
			{Name: "birds", Type: "probabilistic", Input: "activity", Rate: &Rate{Min: 5, Max: 1}, Notes: []int{60}},
		},
	}
	errs := Validate(th)
	if !containsMsg(errs, "invalid rate range") {
		t.Fatalf("expected invalid rate range error, got: %v", errs)
	}
}

func TestValidateCatchesInvalidMIDIValues(t *testing.T) {
	th := Theme{
		Name: "test",
		Sounds: []Sound{
			{Name: "birds", Type: "probabilistic", Input: "activity", Rate: &Rate{Min: 0.1, Max: 1},
				Notes: []int{200}, Channel: 99},
			{Name: "river", Type: "continuous", Input: "activity", Controller: 500, Channel: -1},
		},
	}
	errs := Validate(th)
	if !containsMsg(errs, "invalid MIDI note") {
		t.Fatalf("expected invalid MIDI note error, got: %v", errs)
	}
	if !containsMsg(errs, "invalid MIDI channel") {
		t.Fatalf("expected invalid MIDI channel error, got: %v", errs)
	}
	if !containsMsg(errs, "invalid MIDI CC controller") {
		t.Fatalf("expected invalid CC controller error, got: %v", errs)
	}
}

func TestValidateCatchesMissingSampleGroup(t *testing.T) {
	th := Theme{
		Name: "test",
		Sounds: []Sound{
			{Name: "birds", Type: "probabilistic", Output: "sample", Input: "activity",
				Rate: &Rate{Min: 0.1, Max: 1}, SampleGroup: "/no/such/directory"},
		},
	}
	errs := Validate(th)
	if !containsMsg(errs, "sample_group") {
		t.Fatalf("expected a sample_group error, got: %v", errs)
	}
}

func TestValidateCatchesDuplicateSoundNames(t *testing.T) {
	th := Theme{
		Name: "test",
		Sounds: []Sound{
			{Name: "birds", Type: "probabilistic", Input: "activity", Rate: &Rate{Min: 0.1, Max: 1}, Notes: []int{60}},
			{Name: "birds", Type: "probabilistic", Input: "activity", Rate: &Rate{Min: 0.1, Max: 1}, Notes: []int{62}},
		},
	}
	errs := Validate(th)
	if !containsMsg(errs, "duplicate sound name") {
		t.Fatalf("expected duplicate sound name error, got: %v", errs)
	}
}

func TestValidateAllowsInvertedContinuousRampForCrossfade(t *testing.T) {
	th := Theme{
		Name: "test",
		Sounds: []Sound{
			{Name: "river-gentle", Type: "continuous", Input: "flow",
				Controller: 74, MinValue: 1, MaxValue: 0},
		},
	}
	// MinValue > MaxValue is intentional for crossfade layers and must not
	// be flagged as an "invalid range".
	errs := Validate(th)
	if containsMsg(errs, "invalid") {
		t.Fatalf("did not expect an invalid-range error for a crossfade ramp, got: %v", errs)
	}
}

func TestValidateRejectsSpreadOnContinuous(t *testing.T) {
	th := testTheme()
	th.Sounds[1].Spread = true
	if errs := Validate(th); !containsMsg(errs, "spread only applies to probabilistic sounds") {
		t.Fatalf("expected a spread error, got: %v", errs)
	}
}

func TestValidatePentatonicThemePasses(t *testing.T) {
	th, err := Load(assets.Disk{}, "../../themes/pentatonic/theme.yaml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if errs := Validate(th); len(errs) != 0 {
		t.Fatalf("expected the pentatonic theme to validate cleanly, got: %v", errs)
	}
}

func TestValidatePrograms(t *testing.T) {
	th := testTheme()
	th.Sounds[0].Program = intp(128)
	th.Sounds[1].Bank = 3
	errs := Validate(th)
	if !containsMsg(errs, "invalid MIDI program 128") {
		t.Fatalf("expected an invalid program error, got: %v", errs)
	}
	if !containsMsg(errs, "bank is set but program isn't") {
		t.Fatalf("expected a bank without program error, got: %v", errs)
	}
}

func TestValidateCatchesConflictingProgramsOnAChannel(t *testing.T) {
	th := testTheme()
	th.Sounds[1].Channel = 0
	th.Sounds[0].Program = intp(11)
	th.Sounds[1].Program = intp(32)
	if errs := Validate(th); !containsMsg(errs, "channel 0 already plays bank 0 program 11 for birds") {
		t.Fatalf("expected a conflicting program error, got: %v", errs)
	}

	th.Sounds[1].Program = intp(11)
	if errs := Validate(th); len(errs) != 0 {
		t.Fatalf("sounds agreeing on a channel's program should validate, got: %v", errs)
	}
}

func TestValidateRejectsProgramOnSamples(t *testing.T) {
	th := testTheme()
	th.Sounds[0].Output = "sample"
	th.Sounds[0].SampleGroup = t.TempDir()
	th.Sounds[0].Program = intp(0)
	if errs := Validate(th); !containsMsg(errs, "program only applies to note and cc sounds") {
		t.Fatalf("expected a program-on-sample error, got: %v", errs)
	}
}

func TestValidateMood(t *testing.T) {
	valid := func() Theme {
		th := moodTheme(testMood())
		th.Weather = []Weather{{Name: "storm", Input: "trouble", Build: 1, Clear: 1}}
		return th
	}
	if errs := Validate(valid()); len(errs) != 0 {
		t.Fatalf("expected a valid mood, got: %v", errs)
	}
	noRecovering := valid()
	noRecovering.Mood.Recovering = ""
	if errs := Validate(noRecovering); len(errs) != 0 {
		t.Fatalf("expected a mood without recovering to be valid, got: %v", errs)
	}

	for _, tc := range []struct {
		name   string
		change func(*Theme)
		want   string
	}{
		{"no threat", func(th *Theme) { th.Mood.Threat = "" }, "mood has no threat input"},
		{"threat is weather", func(th *Theme) { th.Mood.Threat = "storm" }, `threat "storm" is weather`},
		{"threat is the mood's", func(th *Theme) { th.Mood.Threat = "mood_calm" }, `threat "mood_calm" is one of the mood's own inputs`},
		{"recovering is weather", func(th *Theme) { th.Mood.Recovering = "storm" }, `recovering "storm" is weather`},
		{"recovering is threat", func(th *Theme) { th.Mood.Recovering = "threat" }, "recovering must differ from threat"},
		{"threshold 0", func(th *Theme) { th.Mood.Threshold = 0 }, "invalid threshold 0 (expected more than 0, up to 1)"},
		{"threshold 1.5", func(th *Theme) { th.Mood.Threshold = 1.5 }, "invalid threshold 1.5"},
		{"crossfade 0", func(th *Theme) { th.Mood.Crossfade = 0 }, "crossfade must be more than 0 seconds"},
		{"confirm -1", func(th *Theme) { th.Mood.Confirm = -1 }, "confirm can't be negative"},
		{"hold -1", func(th *Theme) { th.Mood.Hold = -1 }, "hold can't be negative"},
		{"settle -1", func(th *Theme) { th.Mood.Settle = -1 }, "settle can't be negative"},
		{"weather named mood_threat", func(th *Theme) { th.Weather[0].Name = "mood_threat" }, `weather name "mood_threat" belongs to the mood`},
		{"weather following mood_threat", func(th *Theme) { th.Weather[0].Input = "mood_threat" }, `input "mood_threat" belongs to the mood; weather can only follow the mapping's inputs`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := valid()
			m := *th.Mood
			th.Mood = &m
			tc.change(&th)
			errs := Validate(th)
			if len(errs) != 1 || !containsMsg(errs, tc.want) {
				t.Fatalf("expected just %q, got: %v", tc.want, errs)
			}
		})
	}
}

func TestValidateOptionalInputs(t *testing.T) {
	gauge := func(name, input string) Sound {
		return Sound{Name: name, Type: "continuous", Input: input, Controller: 1}
	}
	th := Theme{Name: "test", Sounds: []Sound{gauge("a", "activity"), gauge("b", "fatal")}}

	th.OptionalInputs = []string{"fatal"}
	if errs := Validate(th); len(errs) != 0 {
		t.Errorf("an optional input a sound uses: %v", errs)
	}
	th.OptionalInputs = []string{"fatal", "unused"}
	if errs := Validate(th); !containsMsg(errs, `optional input "unused" isn't used`) {
		t.Errorf("an optional input nothing uses: %v", errs)
	}
	th.OptionalInputs = []string{"fatal", "fatal"}
	if errs := Validate(th); !containsMsg(errs, `optional input "fatal" is listed twice`) {
		t.Errorf("an optional input listed twice: %v", errs)
	}
}
