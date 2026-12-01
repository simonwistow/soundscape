package cli

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

// withCommands runs a test against a registry of just cs.
func withCommands(t *testing.T, cs ...Command) {
	t.Helper()
	saved := commands
	commands = nil
	t.Cleanup(func() { commands = saved })
	for _, c := range cs {
		Register(c)
	}
}

func TestRunFindsCommandsAndGroups(t *testing.T) {
	var got []string
	record := func(name string) func([]string) error {
		return func(args []string) error {
			got = append(got, name+":"+strings.Join(args, ","))
			return nil
		}
	}
	withCommands(t,
		Command{Name: "validate", Run: record("validate")},
		Command{Group: "hue", Name: "pair", Run: record("pair")},
		Command{Group: "hue", Name: "list", Run: record("list")},
	)

	for _, args := range [][]string{
		{"validate", "forest"},
		{"hue", "pair", "--pin"},
		{"hue", "list"},
	} {
		if !Is(args) {
			t.Errorf("Is(%q) = false", args)
		}
		if code := Run(args, &bytes.Buffer{}); code != 0 {
			t.Errorf("Run(%q) = %d", args, code)
		}
	}
	want := []string{"validate:forest", "pair:--pin", "list:"}
	if !slices.Equal(got, want) {
		t.Errorf("ran %q, want %q", got, want)
	}

	for _, args := range [][]string{nil, {"--theme", "forest"}, {"pair"}, {"forest"}} {
		if Is(args) {
			t.Errorf("Is(%q) = true; a run's flags, or a group's command on its own, isn't a command", args)
		}
	}
}

func TestRunGroupWithoutCommandListsIt(t *testing.T) {
	withCommands(t,
		Command{Group: "hue", Name: "pair", Summary: "pair with a bridge", Run: func([]string) error { return nil }},
		Command{Group: "hue", Name: "list", Summary: "list the lights", Run: func([]string) error { return nil }},
		Command{Group: "midi", Name: "ports", Summary: "list ports", Run: func([]string) error { return nil }},
	)
	for _, args := range [][]string{{"hue"}, {"hue", "bogus"}} {
		var stderr bytes.Buffer
		if code := Run(args, &stderr); code != 2 {
			t.Errorf("Run(%q) = %d, want 2", args, code)
		}
		out := stderr.String()
		if !strings.Contains(out, "soundscape hue list\n      list the lights") || !strings.Contains(out, "soundscape hue pair") {
			t.Errorf("Run(%q) should list the group's commands; said:\n%s", args, out)
		}
		if strings.Contains(out, "midi") {
			t.Errorf("Run(%q) listed another group's commands:\n%s", args, out)
		}
	}
}

func TestRunExitCodes(t *testing.T) {
	withCommands(t,
		Command{Name: "ok", Run: func([]string) error { return nil }},
		Command{Name: "usage", Args: "FILE", Run: func([]string) error { return Usage("needs a file") }},
		Command{Name: "failed", Run: func([]string) error { return ErrFailed }},
		Command{Name: "broken", Run: func([]string) error { return errors.New("it broke") }},
		Command{Name: "flags", Run: func(args []string) error {
			fs := FlagSet("flags")
			fs.SetOutput(&bytes.Buffer{})
			fs.Bool("pin", false, "")
			return Parse(fs, args)
		}},
	)
	for _, tc := range []struct {
		args   []string
		code   int
		stderr string
	}{
		{[]string{"ok"}, 0, ""},
		{[]string{"usage"}, 2, "needs a file\nusage: soundscape usage FILE\n"},
		{[]string{"failed"}, 1, ""},
		{[]string{"broken"}, 1, "it broke\n"},
		{[]string{"flags", "--pin"}, 0, ""},
		{[]string{"flags", "-h"}, 0, ""},
		{[]string{"flags", "--nope"}, 2, ""}, // flag says why itself
		{[]string{"nope"}, 2, "soundscape: no command \"nope\" (see soundscape help)\n"},
	} {
		var stderr bytes.Buffer
		code := Run(tc.args, &stderr)
		if code != tc.code || stderr.String() != tc.stderr {
			t.Errorf("Run(%q) = %d, %q; want %d, %q", tc.args, code, stderr.String(), tc.code, tc.stderr)
		}
	}
}

func TestRegisterRefusesClashes(t *testing.T) {
	run := func([]string) error { return nil }
	for _, tc := range []struct {
		name        string
		first, then Command
	}{
		{"same command", Command{Name: "themes", Run: run}, Command{Name: "themes", Run: run}},
		{"same group command", Command{Group: "hue", Name: "pair", Run: run}, Command{Group: "hue", Name: "pair", Run: run}},
		{"command named after a group", Command{Group: "hue", Name: "pair", Run: run}, Command{Name: "hue", Run: run}},
		{"group named after a command", Command{Name: "hue", Run: run}, Command{Group: "hue", Name: "pair", Run: run}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withCommands(t, tc.first)
			defer func() {
				if recover() == nil {
					t.Errorf("registering %q after %q didn't panic", tc.then.Path(), tc.first.Path())
				}
			}()
			Register(tc.then)
		})
	}
}

func TestHelpListsTopLevelCommandsFirst(t *testing.T) {
	run := func([]string) error { return nil }
	withCommands(t,
		Command{Group: "hue", Name: "pair", Args: "[--pin]", Summary: "pair", Run: run},
		Command{Name: "validate", Args: "THEME", Summary: "check a theme", Run: run},
		Command{Group: "midi", Name: "ports", Summary: "ports", Run: run},
		Command{Name: "export", Summary: "export", Run: run},
	)
	var b bytes.Buffer
	Help(&b)
	want := "" +
		"  soundscape export\n      export\n" +
		"  soundscape validate THEME\n      check a theme\n" +
		"  soundscape hue pair [--pin]\n      pair\n" +
		"  soundscape midi ports\n      ports\n"
	if b.String() != want {
		t.Errorf("Help wrote\n%s\nwant\n%s", b.String(), want)
	}
}
