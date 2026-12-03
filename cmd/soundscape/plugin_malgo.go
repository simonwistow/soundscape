//go:build malgo

package main

// The speakers' miniaudio backend is only built in on request: it needs
// cgo, and oto, the default, does the same job.
import _ "github.com/simonwistow/soundscape/internal/audio/malgo" // --output speakers:backend=malgo
