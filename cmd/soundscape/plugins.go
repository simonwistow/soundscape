package main

// The parts soundscape is built with. Each registers what it brings - a
// --source or --output kind, a lights driver, soundscape commands - in its
// init(), so adding one is a line here.
import (
	_ "github.com/simonwistow/soundscape/internal/audio"      // --output speakers
	_ "github.com/simonwistow/soundscape/internal/audio/oto"  // the speakers' oto backend
	_ "github.com/simonwistow/soundscape/internal/fastly"     // --source fastly
	_ "github.com/simonwistow/soundscape/internal/hue"        // the hue and hue-entertainment lights drivers; soundscape hue
	_ "github.com/simonwistow/soundscape/internal/lights"     // --output lights
	_ "github.com/simonwistow/soundscape/internal/midi"       // --output midi, midi-virtual and midi-file; soundscape midi
	_ "github.com/simonwistow/soundscape/internal/osc"        // --output osc
	_ "github.com/simonwistow/soundscape/internal/prometheus" // --source prometheus
	_ "github.com/simonwistow/soundscape/internal/record"     // --output file
	_ "github.com/simonwistow/soundscape/internal/synth"      // soundscape soundfont
	_ "github.com/simonwistow/soundscape/internal/telemetry"  // --source file, --output telemetry
	_ "github.com/simonwistow/soundscape/internal/wikipedia"  // --source wikipedia
)
