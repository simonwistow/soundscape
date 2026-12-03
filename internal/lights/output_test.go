package lights

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/output"
)

// --output lights reloads its file against the theme and mapping as they
// are now: a binding to an input that only a reloaded mapping provides
// is refused before the reload and accepted after it.
func TestOutputReloadsAgainstRebind(t *testing.T) {
	old := consoleOut
	consoleOut = &bytes.Buffer{}
	defer func() { consoleOut = old }()

	path := filepath.Join(t.TempDir(), "l.yaml")
	write := func(input string) {
		t.Helper()
		yaml := "fixtures:\n  lamp: { driver: console }\nbindings: [ { fixture: lamp, input: " + input + ", color: \"#ff0000\" } ]\n"
		if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("trouble")
	k, ok := output.Lookup("lights")
	if !ok {
		t.Fatal("no lights output")
	}
	spec, err := output.ParseSpec("lights:" + path + ",preview=true")
	if err != nil {
		t.Fatal(err)
	}
	o, err := k.Open(spec, output.Env{Names: output.Names{Inputs: []string{"trouble"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer o.(interface{ Close() error }).Close()
	w, ok := o.(output.Watcher)
	if !ok || len(w.Files()) != 1 || w.Files()[0] != path {
		t.Fatalf("lights output doesn't watch %s", path)
	}

	write("errors")
	if err := w.Reload(path); err == nil || !strings.Contains(err.Error(), "keeping previous lights") {
		t.Errorf("reload binding to an input nothing has: %v", err)
	}
	o.(output.Rebinder).Rebind(output.Names{Inputs: []string{"trouble", "errors"}})
	if err := w.Reload(path); err != nil {
		t.Errorf("reload after the mapping gained errors: %v", err)
	}
	if !k.Offline(spec) {
		t.Error("a preview isn't offline")
	}
}

// A preview rendered faster than real time draws pulses on the render's
// clock, so they show.
func TestPreviewDrawsPulsesOnTheRendersClock(t *testing.T) {
	var buf bytes.Buffer
	old := consoleOut
	consoleOut = &buf
	defer func() { consoleOut = old }()
	path := filepath.Join(t.TempDir(), "lights.yaml")
	if err := os.WriteFile(path, []byte(pulseYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	k, _ := output.Lookup("lights")
	spec, err := output.ParseSpec("lights:" + path + ",preview=true")
	if err != nil {
		t.Fatal(err)
	}
	v := clock.NewVirtual(at(0))
	o, err := k.Open(spec, output.Env{Clock: v, Names: output.Names{Sounds: map[string]string{"birds": "activity"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer o.(interface{ Close() error }).Close()
	_ = o.Send(event.Sample{Actor: "birds", Velocity: 1})
	v.Advance(at(0).Add(time.Second))
	// The first draw is a tick after the flash, once it's faded a little.
	if !strings.Contains(buf.String(), "*lamp") || !strings.Contains(buf.String(), " 94%") {
		t.Errorf("a second into the render, the console printed %q; want the flash", buf.String())
	}
}
