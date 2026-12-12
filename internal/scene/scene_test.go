package scene

import (
	"bufio"
	"encoding/json"
	"io"
	"maps"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/output"
)

var forest = output.Names{Inputs: []string{"activity", "flow", "quirks", "trouble", "storm"}}

func TestBindDefaultsAndOptions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options map[string]string
		inputs  []string
		want    map[string]string
		err     string
	}{
		{"forest", nil, forest.Inputs,
			map[string]string{"wind": "storm", "water": "flow", "birds": "activity", "weather": "storm"}, ""},
		// Without weather, wind and weather fall back to trouble.
		{"no weather", nil, []string{"activity", "flow", "trouble"},
			map[string]string{"wind": "trouble", "water": "flow", "birds": "activity", "weather": "trouble"}, ""},
		// A dial with nothing to follow is left to its slider.
		{"sparse", nil, []string{"activity"}, map[string]string{"birds": "activity"}, ""},
		{"option", map[string]string{"wind": "quirks"}, forest.Inputs,
			map[string]string{"wind": "quirks", "water": "flow", "birds": "activity", "weather": "storm"}, ""},
		{"unknown", map[string]string{"water": "bandwidth"}, forest.Inputs, nil, `no input "bandwidth"`},
	} {
		got, err := Bind(tc.options, tc.inputs)
		switch {
		case tc.err != "":
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: error %v, want %q", tc.name, err, tc.err)
			}
		case err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case !maps.Equal(got, tc.want):
			t.Errorf("%s: binds %v, want %v", tc.name, got, tc.want)
		}
	}
}

// stream opens the page's event stream and returns its events, name and
// data, as they come.
func stream(t *testing.T, o *Output) <-chan [2]string {
	t.Helper()
	resp, err := http.Get(o.URL() + "events")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type %q", ct)
	}
	out := make(chan [2]string, 16)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		var name, data string
		for sc.Scan() {
			switch line := sc.Text(); {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "" && name != "":
				out <- [2]string{name, data}
				name, data = "", ""
			}
		}
	}()
	return out
}

func next(t *testing.T, events <-chan [2]string) (string, map[string]any) {
	t.Helper()
	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("stream ended")
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(ev[1]), &v); err != nil {
			t.Fatalf("%s: %v", ev[1], err)
		}
		return ev[0], v
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
	return "", nil
}

func listen(t *testing.T, options map[string]string) *Output {
	t.Helper()
	o, err := Listen("127.0.0.1:0", options, forest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { o.Close() })
	return o
}

func TestStreamsScenesAndSounds(t *testing.T) {
	o := listen(t, nil)
	now := time.UnixMilli(1765550000000)
	// A page that opens between ticks gets the latest scene at once.
	o.OnInputs(now, map[string]float64{"activity": 0.4, "flow": 1.3, "storm": 0.2, "trouble": math.NaN()})
	events := stream(t, o)

	name, v := next(t, events)
	if name != "scene" {
		t.Fatalf("first event %q, want scene", name)
	}
	dials := v["dials"].(map[string]any)
	if dials["birds"] != 0.4 || dials["water"] != 1.0 || dials["wind"] != 0.2 || dials["weather"] != 0.2 {
		t.Errorf("dials %v: want birds 0.4, water clamped to 1, wind and weather 0.2", dials)
	}
	inputs := v["inputs"].(map[string]any)
	if _, ok := inputs["trouble"]; ok {
		t.Errorf("inputs %v: a NaN should be left out", inputs)
	}
	if v["t"] != float64(now.UnixMilli()) {
		t.Errorf("t = %v", v["t"])
	}

	// Loops and controls are left out; one-shots come through.
	o.Send(event.Sample{Actor: "river-gentle", Group: "/x/samples/river-gentle", Loop: true, Velocity: 1})
	o.Send(event.Control{Actor: "wind", Value: 0.3})
	o.Send(event.Sample{Actor: "thunder", Group: "/x/samples/thunder", Velocity: 0.8, Pan: -0.5, Pitch: 0.9})
	o.Send(event.Note{Actor: "bell", Velocity: 127})

	name, v = next(t, events)
	if name != "sound" || v["sound"] != "thunder" || v["group"] != "thunder" || v["gain"] != 0.8 || v["pan"] != -0.5 {
		t.Errorf("got %s %v, want thunder's sample", name, v)
	}
	name, v = next(t, events)
	if name != "sound" || v["sound"] != "bell" || v["gain"] != 1.0 {
		t.Errorf("got %s %v, want the bell's note", name, v)
	}
}

func get(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func TestPagesKnowTheirStream(t *testing.T) {
	o := listen(t, nil)
	for name, page := range Styles {
		if !strings.Contains(string(page), `<body data-stream="">`) {
			t.Errorf("%s.html's body should have an empty data-stream for the server to fill in", name)
		}
		if body := get(t, o.URL()+name); !strings.Contains(body, `<body data-stream="/events">`) {
			t.Errorf("/%s doesn't point at its stream", name)
		}
	}
	if body := get(t, o.URL()); !strings.Contains(body, "<title>Pixel forest</title>") {
		t.Error("/ isn't the pixel forest by default")
	}
	if resp, err := http.Get(o.URL() + "nope"); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET /nope: %s", resp.Status)
		}
	}
}

func TestStyleOption(t *testing.T) {
	o := listen(t, map[string]string{"style": "ink"})
	if body := get(t, o.URL()); !strings.Contains(body, "<title>Ink forest</title>") {
		t.Error("style=ink: / isn't the ink forest")
	}
	o = listen(t, map[string]string{"style": "lowpoly"})
	if body := get(t, o.URL()); !strings.Contains(body, "<title>Low-poly forest</title>") {
		t.Error("style=lowpoly: / isn't the low-poly forest")
	}
	if _, err := Listen("127.0.0.1:0", map[string]string{"style": "oils"}, forest); err == nil || !strings.Contains(err.Error(), "want one of ink, lowpoly, pixel") {
		t.Errorf("style=oils: error %v", err)
	}
}

func TestRebindLeavesAMissingInputToItsSlider(t *testing.T) {
	o := listen(t, map[string]string{"wind": "quirks"})
	o.Rebind(output.Names{Inputs: []string{"activity", "flow", "storm"}})
	want := map[string]string{"water": "flow", "birds": "activity", "weather": "storm"}
	if got := o.Binds(); !maps.Equal(got, want) {
		t.Errorf("binds %v, want %v", got, want)
	}
	o.Rebind(forest)
	if got := o.Binds()["wind"]; got != "quirks" {
		t.Errorf("wind follows %q once quirks is back, want quirks", got)
	}
}

func TestCloseEndsStreams(t *testing.T) {
	o, err := Listen("127.0.0.1:0", nil, forest)
	if err != nil {
		t.Fatal(err)
	}
	events := stream(t, o)
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-events:
		if ok {
			t.Error("an event after Close")
		}
	case <-time.After(3 * time.Second):
		t.Error("the stream is still open after Close")
	}
	// Nothing after Close reaches anyone, or panics.
	o.OnInputs(time.Now(), map[string]float64{"flow": 0.5})
	o.Send(event.Sample{Actor: "birds", Velocity: 0.5})
}

func TestPageURL(t *testing.T) {
	o := listen(t, nil)
	if !strings.HasPrefix(o.URL(), "http://127.0.0.1:") || !strings.HasSuffix(o.URL(), "/") {
		t.Errorf("URL %q", o.URL())
	}
	all, err := Listen("0.0.0.0:0", nil, forest)
	if err != nil {
		t.Skip(err)
	}
	defer all.Close()
	if !strings.HasPrefix(all.URL(), "http://localhost:") {
		t.Errorf("listening everywhere: URL %q, want localhost", all.URL())
	}
}
