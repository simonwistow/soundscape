package main

// The parts soundscape is built with. Each registers what it brings - a
// --source or --output kind, a lights driver, an audio backend, soundscape
// commands - in its init(), so adding one is an import.
//
// These are always built in: the rest of soundscape uses them.
//
// The others each have a file of their own, plugin_NAME.go, which a build
// tag leaves out: -tags nohue,nomidi builds soundscape without Philips Hue
// or MIDI, say. The malgo audio backend is the other way round, built in
// only with -tags malgo. README.md lists the tags.
import (
	_ "github.com/simonwistow/soundscape/internal/audio"  // --output speakers
	_ "github.com/simonwistow/soundscape/internal/lights" // --output lights
	_ "github.com/simonwistow/soundscape/internal/synth"  // soundscape soundfont
)
