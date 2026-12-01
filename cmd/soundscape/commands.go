package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/cli"
	"github.com/simonwistow/soundscape/internal/lights"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/theme"
)

// The commands that need what only main has: the bundled assets, how a
// run picks its source and mapping, and the build's version. The rest
// register themselves from the packages they belong to.
func init() {
	cli.Register(cli.Command{
		Name: "validate", Args: "[--source SOURCE] [--mappings MAPPING] [--lights FILE] THEME",
		Summary: "check a theme, and the mapping or lights file it would play with",
		Run:     runValidate,
	})
	cli.Register(cli.Command{
		Name:    "themes",
		Summary: "list the themes and mappings a name can pick, and where each comes from",
		Run:     noArgs("themes", runThemes),
	})
	cli.Register(cli.Command{
		Name: "export", Args: "THEME|MAPPING [DIRECTORY]",
		Summary: "copy a built-in theme or mapping to disk, to edit",
		Run:     runExport,
	})
	cli.Register(cli.Command{
		Name:    "version",
		Summary: "print soundscape's version",
		Run: noArgs("version", func() error {
			fmt.Println("soundscape", buildVersion())
			return nil
		}),
	})
	cli.Register(cli.Command{
		Name:    "help",
		Summary: "list these commands, and the flags for playing",
		Run: noArgs("help", func() error {
			flag.CommandLine.SetOutput(os.Stdout)
			usage()
			return nil
		}),
	})
}

// usage is soundscape -h, and soundscape help.
func usage() {
	w := flag.CommandLine.Output()
	fmt.Fprint(w, "usage: soundscape [flags]   play a soundscape\n   or: soundscape COMMAND ...\n\nCommands:\n")
	cli.Help(w)
	fmt.Fprint(w, "\nFlags:\n")
	flag.PrintDefaults()
}

func noArgs(name string, run func() error) func([]string) error {
	return func(args []string) error {
		if len(args) != 0 {
			return cli.Usage("soundscape %s takes no arguments", name)
		}
		return run()
	}
}

// runValidate implements `soundscape validate [--source S] [--mappings M]
// [--lights FILE] <theme>`: load the theme, by name or path, and report
// every problem theme.Validate finds, plus, with --source or --mappings,
// the mapping's own problems, whether it suits the source, and any theme
// inputs it leaves unbound, and with --lights, the lights file's. The
// mapping is picked as for a run. Fails if anything is found.
func runValidate(args []string) error {
	fs := cli.FlagSet("validate")
	sourceFlag := fs.String("source", "", "also check the mapping for this source against the theme")
	mappingsFlag := fs.String("mappings", "", "also check this mapping (a name or a path) against the theme")
	lightsFlag := fs.String("lights", "", "also check this lights file against the theme")
	if err := checkRemovedFlags(args); err != nil {
		return cli.Usage("%v", err)
	}
	if err := cli.Parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return cli.Usage("soundscape validate takes one theme")
	}
	themeFile, err := assets.Theme(fs.Arg(0))
	if err != nil {
		return err
	}
	path := themeFile.String()

	th, err := theme.Load(themeFile.FS, themeFile.Path)
	if err != nil {
		return fmt.Errorf("%s: failed to load: %w", path, err)
	}
	issues := theme.Validate(th)
	var checkedMapping mapping.Mapping

	if *sourceFlag != "" || *mappingsFlag != "" {
		var mappingFile assets.File
		kind := ""
		if *sourceFlag != "" {
			spec, f, err := pickSource(*sourceFlag, *mappingsFlag)
			if err != nil {
				return err
			}
			mappingFile, kind = f, spec.Kind
		} else if mappingFile, err = assets.Mapping(*mappingsFlag); err != nil {
			return err
		}
		mappingPath := mappingFile.String()
		m, err := mapping.Load(mappingFile.FS, mappingFile.Path)
		if err != nil {
			return fmt.Errorf("%s: failed to load: %w", mappingPath, err)
		}
		for _, issue := range mapping.Validate(m) {
			issues = append(issues, fmt.Errorf("%s: %w", mappingPath, issue))
		}
		if k, ok := source.Lookup(kind); ok {
			for _, issue := range mapping.CheckSource(m, k) {
				issues = append(issues, fmt.Errorf("%s: %w", mappingPath, issue))
			}
		}
		checkedMapping = m
		for _, name := range mapping.Unbound(m, theme.Inputs(th)) {
			issues = append(issues, fmt.Errorf("input %q is used by the theme but not provided by %s", name, mappingPath))
		}
	}

	if *lightsFlag != "" {
		cfg, err := lights.Load(assets.Disk{}, *lightsFlag)
		if err != nil {
			issues = append(issues, err)
		} else {
			// Without --source or --mappings, only the theme's own inputs
			// are known.
			for _, issue := range cfg.Check(names(th, checkedMapping)) {
				issues = append(issues, fmt.Errorf("%s: %w", *lightsFlag, issue))
			}
		}
	}

	if len(issues) == 0 {
		fmt.Printf("%s: OK (%d sounds, inputs: %s)\n", path, len(th.Sounds), strings.Join(theme.Inputs(th), ", "))
		return nil
	}

	fmt.Printf("%s: %d problem(s) found\n", path, len(issues))
	for _, issue := range issues {
		fmt.Printf("  - %v\n", issue)
	}
	return cli.ErrFailed
}
