// Package cli holds soundscape's subcommands. Each package that brings
// one registers it in init(), as lights drivers do, so a plugin such as
// internal/hue carries its own commands and main only has to import it:
//
//	func init() {
//		cli.Register(cli.Command{Group: "hue", Name: "list", Summary: "...", Run: runList})
//	}
//
// A command with a Group is run as `soundscape GROUP NAME`; one without is
// `soundscape NAME`.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Command is one subcommand.
type Command struct {
	Group   string // "hue" for `soundscape hue pair`; "" for a top-level command
	Name    string
	Args    string // the arguments it takes, for help: "[--pin] [--bridge IP]"
	Summary string // one line, for help
	// Run runs it with the arguments after its name. An error from Usage
	// or Parse exits 2, ErrFailed exits 1 quietly (the command has said
	// why), and any other error is printed and exits 1.
	Run func(args []string) error
}

// Path is how it's typed: "hue pair", or "validate".
func (c Command) Path() string {
	if c.Group == "" {
		return c.Name
	}
	return c.Group + " " + c.Name
}

// ErrFailed is returned by a command that has already said what went
// wrong, to exit 1 without printing anything more.
var ErrFailed = errors.New("failed")

// usageError is a mistake in how a command was called.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// Usage reports a mistake in how a command was called: it's printed with
// the command's usage, and exits 2.
func Usage(format string, args ...any) error {
	return usageError{fmt.Sprintf(format, args...)}
}

// FlagSet makes a command's flag set, which reports errors to Parse
// rather than exiting.
func FlagSet(c string) *flag.FlagSet {
	return flag.NewFlagSet("soundscape "+c, flag.ContinueOnError)
}

// Parse parses a command's flags; a bad flag is a usage error, and -h is
// flag.ErrHelp, which exits 0.
func Parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{"" /* flag has printed it, and the flags */}
	}
	return nil
}

var commands []Command

// Register adds a command. It panics on a name that's taken, or a
// top-level command named after a group, since one would hide the other.
func Register(c Command) {
	if c.Name == "" || c.Run == nil {
		panic("cli: a command needs a Name and a Run")
	}
	for _, o := range commands {
		if o.Path() == c.Path() || (c.Group == "" && o.Group == c.Name) || (o.Group == "" && o.Name == c.Group) {
			panic(fmt.Sprintf("cli: %q registered twice", c.Path()))
		}
	}
	commands = append(commands, c)
}

// Commands lists the registered commands: top-level ones first, then each
// group's, sorted.
func Commands() []Command {
	out := slices.Clone(commands)
	slices.SortFunc(out, func(a, b Command) int {
		if (a.Group == "") != (b.Group == "") {
			if a.Group == "" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path(), b.Path())
	})
	return out
}

// Is reports whether args (os.Args[1:]) name a command or a group, so
// main knows to Run them rather than play.
func Is(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, c := range commands {
		if c.Name == args[0] && c.Group == "" || c.Group == args[0] {
			return true
		}
	}
	return false
}

// Run runs the command args name, and returns the exit code.
func Run(args []string, stderr io.Writer) int {
	c, rest, err := find(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	err = c.Run(rest)
	var ue usageError
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, ErrFailed):
		return 1
	case errors.As(err, &ue):
		if ue.msg != "" {
			fmt.Fprintln(stderr, ue.msg)
			fmt.Fprintf(stderr, "usage: soundscape %s\n", strings.TrimSpace(c.Path()+" "+c.Args))
		}
		return 2
	default:
		fmt.Fprintln(stderr, err)
		return 1
	}
}

func find(args []string) (Command, []string, error) {
	var group []Command
	for _, c := range commands {
		if c.Group == "" && c.Name == args[0] {
			return c, args[1:], nil
		}
		if c.Group == args[0] {
			group = append(group, c)
		}
	}
	if len(group) == 0 {
		return Command{}, nil, fmt.Errorf("soundscape: no command %q (see soundscape help)", args[0])
	}
	if len(args) > 1 {
		for _, c := range group {
			if c.Name == args[1] {
				return c, args[2:], nil
			}
		}
	}
	var b strings.Builder
	if len(args) > 1 {
		fmt.Fprintf(&b, "soundscape %s: no command %q; ", args[0], args[1])
	}
	fmt.Fprintf(&b, "soundscape %s takes one of:\n", args[0])
	list(&b, Commands(), args[0])
	return Command{}, nil, errors.New(strings.TrimRight(b.String(), "\n"))
}

// Help writes the list of commands, for soundscape help and -h.
func Help(w io.Writer) {
	list(w, Commands(), "")
}

// list writes the commands in group (or every command, for ""), each with
// its summary on the line below.
func list(w io.Writer, cs []Command, group string) {
	for _, c := range cs {
		if group != "" && c.Group != group {
			continue
		}
		line := c.Path()
		if c.Args != "" {
			line += " " + c.Args
		}
		fmt.Fprintf(w, "  soundscape %s\n      %s\n", line, c.Summary)
	}
}
