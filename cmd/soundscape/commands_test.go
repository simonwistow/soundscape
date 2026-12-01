package main

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/cli"
)

// The plugins' commands only exist if main imports their packages, so
// check they're all there.
func TestEveryCommandIsRegistered(t *testing.T) {
	var got []string
	for _, c := range cli.Commands() {
		got = append(got, c.Path())
		if c.Summary == "" {
			t.Errorf("soundscape %s has no summary for help", c.Path())
		}
	}
	want := []string{
		"export", "help", "themes", "validate", "version",
		"hue list", "hue pair", "midi ports", "soundfont presets",
	}
	if !slices.Equal(got, want) {
		t.Errorf("commands are %q, want %q", got, want)
	}
}

// TestMain lets a test run the real main, as the binary would run, with
// SOUNDSCAPE_RUN_MAIN set and the arguments after "--".
func TestMain(m *testing.M) {
	if os.Getenv("SOUNDSCAPE_RUN_MAIN") == "1" {
		i := slices.Index(os.Args, "--")
		os.Args = append([]string{"soundscape"}, os.Args[i+1:]...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runMain runs soundscape with args, and returns what it wrote and its
// exit code.
func runMain(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "SOUNDSCAPE_RUN_MAIN=1")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestHelpListsCommandsAndFlags(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}} {
		out, code := runMain(t, args...)
		if code != 0 {
			t.Errorf("soundscape %s exited %d", args[0], code)
		}
		for _, want := range []string{"soundscape hue pair", "soundscape validate", "-theme string", "-output value"} {
			if !strings.Contains(out, want) {
				t.Errorf("soundscape %s doesn't mention %q; wrote:\n%s", args[0], want, out)
			}
		}
	}
}

func TestUnknownCommandIsAnError(t *testing.T) {
	out, code := runMain(t, "lights-list")
	if code != 2 || !strings.Contains(out, `no command "lights-list"`) {
		t.Errorf("soundscape lights-list = %d, %q; want 2 and no such command", code, out)
	}
}
