package synth

import (
	"fmt"

	"github.com/simonwistow/soundscape/internal/cli"
)

func init() {
	cli.Register(cli.Command{
		Group: "soundfont", Name: "presets", Args: "FILE.sf2",
		Summary: "list the instruments a theme's program and bank can pick from a SoundFont",
		Run:     runPresets,
	})
}

// runPresets implements `soundscape soundfont presets FILE.sf2`.
func runPresets(args []string) error {
	if len(args) != 1 {
		return cli.Usage("soundscape soundfont presets takes one SoundFont file")
	}
	presets, err := Presets(args[0])
	if err != nil {
		return err
	}
	fmt.Println("bank  program  name")
	for _, p := range presets {
		fmt.Printf("%4d  %7d  %s\n", p.Bank, p.Program, p.Name)
	}
	return nil
}
