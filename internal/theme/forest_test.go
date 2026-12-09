package theme

import (
	"encoding/binary"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/sampler"
)

// forestFS is the repository, which holds the forest theme on disk.
var forestFS = os.DirFS("../..")

func loadForest(t *testing.T) Theme {
	t.Helper()
	th, err := Load(forestFS, "themes/forest/theme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return th
}

// soundOn returns the forest's sound that plays group, a directory under
// themes/forest/samples.
func soundOn(t *testing.T, th Theme, group string) Sound {
	t.Helper()
	want := path.Join("themes/forest/samples", group)
	for _, s := range th.Sounds {
		if s.SampleGroup == want {
			return s
		}
	}
	t.Fatalf("no forest sound plays %s", want)
	return Sound{}
}

// wavFormat reads a WAV file's channels, sample rate and bits per sample.
func wavFormat(t *testing.T, file string) (channels, rate, bits int) {
	t.Helper()
	b, err := fs.ReadFile(forestFS, file)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		t.Fatalf("%s isn't a WAV file", file)
	}
	for p := 12; p+8 <= len(b); {
		size := int(binary.LittleEndian.Uint32(b[p+4 : p+8]))
		if string(b[p:p+4]) == "fmt " && p+24 <= len(b) {
			return int(binary.LittleEndian.Uint16(b[p+10:])), int(binary.LittleEndian.Uint32(b[p+12:])),
				int(binary.LittleEndian.Uint16(b[p+22:]))
		}
		p += 8 + size + size%2
	}
	t.Fatalf("%s has no fmt chunk", file)
	return 0, 0, 0
}

// The forest's production sounds each follow an optional input, start
// silent, and play samples in the same format as the rest.
func TestForestProductionSounds(t *testing.T) {
	th := loadForest(t)
	for _, tc := range []struct{ input, group string }{
		{"new_issues", "crows"},
		{"unhandled", "grass"},
		{"fatal", "raven"},
		{"regressions", "magpie"},
		{"resolutions", "chime"},
		{"retries", "frog"},
		{"timeouts", "creak"},
		{"cron_failures", "owl"},
		{"outages", "blackbird-alarm"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			if !slices.Contains(th.OptionalInputs, tc.input) {
				t.Errorf("%s isn't one of the forest's optional inputs", tc.input)
			}
			s := soundOn(t, th, tc.group)
			if s.Input != tc.input {
				t.Errorf("%s follows %q, want %q", s.Name, s.Input, tc.input)
			}
			if s.Rate == nil || s.Rate.Min != 0 {
				t.Errorf("%s's rate is %+v, want min 0 so it's silent while unbound", s.Name, s.Rate)
			}
			checkGroup(t, s.SampleGroup)
		})
	}
}

// checkGroup loads a sample group as the player would, and checks every
// file is mono 16-bit 44.1 kHz, like every other sample.
func checkGroup(t *testing.T, dir string) {
	t.Helper()
	if _, err := sampler.LoadGroup(forestFS, dir, 44100); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(forestFS, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".wav") {
			continue
		}
		file := path.Join(dir, e.Name())
		if ch, rate, bits := wavFormat(t, file); ch != 1 || rate != 44100 || bits != 16 {
			t.Errorf("%s is %d channels, %d Hz, %d-bit; want mono 44100 Hz 16-bit", file, ch, rate, bits)
		}
	}
}

// The forest's mood plays three music beds, calm, threat and recovering,
// which loop in step and stay silent under a mapping without threat.
func TestForestMoodBeds(t *testing.T) {
	th := loadForest(t)
	if th.Mood == nil || th.Mood.Threat != "threat" || th.Mood.Recovering != "recovering" {
		t.Fatalf("the forest's mood is %+v, want one on threat and recovering", th.Mood)
	}
	for _, in := range []string{"threat", "recovering"} {
		if !slices.Contains(th.OptionalInputs, in) {
			t.Errorf("%s isn't one of the forest's optional inputs", in)
		}
	}
	var lengths []int
	for _, in := range MoodInputs {
		var bed *Sound
		for i, s := range th.Sounds {
			if s.Input == in && s.Output == "sample_loop" {
				bed = &th.Sounds[i]
			}
		}
		if bed == nil {
			t.Errorf("no sample_loop bed follows %s", in)
			continue
		}
		if bed.MinValue != 0 {
			t.Errorf("%s's min_value is %v, want 0", bed.Name, bed.MinValue)
		}
		checkGroup(t, bed.SampleGroup)
		g, err := sampler.LoadGroup(forestFS, bed.SampleGroup, 44100)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range g.Samples {
			lengths = append(lengths, s.Length)
		}
	}
	for _, n := range lengths {
		if d := float64(n-lengths[0]) / float64(lengths[0]); d > 0.01 || d < -0.01 {
			t.Errorf("the beds are %v frames long, want them within 1%% of each other", lengths)
			break
		}
	}
	// Each bed is four bars at 100 BPM, so its loop lands on a bar line.
	const bars = 4 * 4 * 60 * 44100 / 100
	for _, n := range lengths {
		if n != bars {
			t.Errorf("the beds are %v frames long, want %d each, four bars at 100 BPM", lengths, bars)
			break
		}
	}
}

// layerSound is one of the forest's distant layers: the sound on group
// follows input, and plays no louder than loudest, for distance.
type layerSound struct {
	input, group string
	loudest      float64
}

// checkLayer checks each of a layer's sounds follows an optional input,
// is silent while it's unbound, plays quietly, and has samples in the
// same format as the rest.
func checkLayer(t *testing.T, sounds []layerSound) {
	t.Helper()
	th := loadForest(t)
	for _, tc := range sounds {
		t.Run(tc.input+"/"+tc.group, func(t *testing.T) {
			if !slices.Contains(th.OptionalInputs, tc.input) {
				t.Errorf("%s isn't one of the forest's optional inputs", tc.input)
			}
			s := soundOn(t, th, tc.group)
			if s.Input != tc.input {
				t.Errorf("%s follows %q, want %q", s.Name, s.Input, tc.input)
			}
			switch s.Output {
			case "sample_loop":
				if s.MinValue != 0 || s.MaxValue > tc.loudest {
					t.Errorf("%s's gain runs %v..%v, want 0..at most %v", s.Name, s.MinValue, s.MaxValue, tc.loudest)
				}
			default:
				if s.Rate == nil || s.Rate.Min != 0 {
					t.Errorf("%s's rate is %+v, want min 0 so it's silent while unbound", s.Name, s.Rate)
				}
				if s.Velocity == nil || s.Velocity.Max > tc.loudest {
					t.Errorf("%s's velocity is %+v, want at most %v for distance", s.Name, s.Velocity, tc.loudest)
				}
			}
			checkGroup(t, s.SampleGroup)
		})
	}
}

// The village workshop plays Jira's tickets at middle distance.
func TestForestVillage(t *testing.T) {
	checkLayer(t, []layerSound{
		{"tickets_new", "hand-bell", 0.5},
		{"tickets_moved", "footsteps", 0.5},
		{"tickets_commented", "pen", 0.5},
		{"tickets_resolved", "woodblock", 0.5},
		{"sla_breaches", "knocking", 0.5},
	})
}

// Distant industry plays CI builds, further off than the village.
func TestForestIndustry(t *testing.T) {
	checkLayer(t, []layerSound{
		{"builds_running", "machinery-hum", 0.4},
		{"builds_running", "hammering", 0.4},
		{"builds_passed", "steam", 0.4},
		{"builds_failed", "clank", 0.4},
		{"main_red", "buzzer", 0.4},
	})
}

// The factory buzzer keeps sounding, now and then, while a main branch is
// red, and never while none is.
func TestForestBuzzerSoundsWhileMainIsRed(t *testing.T) {
	buzzes := func(red float64) int {
		out := &recordingOutput{}
		engine := NewEngineWithSeed(loadForest(t), out, 1)
		engine.after = func(_ time.Duration, f func()) { f() }
		for ts := int64(1000); ts < 1120; ts++ {
			engine.Process(ts, map[string]float64{"main_red": red})
		}
		n := 0
		for _, e := range out.events {
			if s, ok := e.(event.Sample); ok && s.Actor == "buzzer" {
				n++
			}
		}
		return n
	}
	if n := buzzes(1); n < 3 || n > 15 {
		t.Errorf("the buzzer sounded %d times in two minutes of red, want several (about 6)", n)
	}
	if n := buzzes(0); n != 0 {
		t.Errorf("the buzzer sounded %d times in two minutes with nothing red, want none", n)
	}
}

// The forest's event sounds play once per event when a source reports
// events; the buzzer and the woodpecker follow levels.
func TestForestEventSoundsPlayOncePerEvent(t *testing.T) {
	th := loadForest(t)
	events := []string{
		"crows", "grass", "raven", "magpies", "chime", "frogs",
		"creaking-branch", "tawny-owl", "blackbird-alarm",
		"hand-bell", "footsteps", "pen", "woodblock", "knocking",
		"steam", "clank",
	}
	for _, s := range th.Sounds {
		want := ""
		if slices.Contains(events, s.Name) {
			want = "events"
		}
		if s.Trigger != want {
			t.Errorf("%s: trigger %q, want %q", s.Name, s.Trigger, want)
		}
		if want == "events" && (s.Rate == nil || s.Rate.Max <= 0) {
			t.Errorf("%s: no rate to fall back on without events", s.Name)
		}
	}
}
