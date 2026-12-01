package midi

import (
	"fmt"

	"github.com/simonwistow/soundscape/internal/cli"
)

func init() {
	cli.Register(cli.Command{
		Group: "midi", Name: "ports",
		Summary: "list the MIDI output ports --output midi:PORT can send to",
		Run:     runPorts,
	})
}

// runPorts implements `soundscape midi ports`.
func runPorts(args []string) error {
	if len(args) != 0 {
		return cli.Usage("soundscape midi ports takes no arguments")
	}
	ports, err := Ports()
	if err != nil {
		return err
	}
	if len(ports) == 0 {
		fmt.Println("no MIDI output ports (--output midi-virtual:NAME creates one)")
		return nil
	}
	for _, p := range ports {
		fmt.Println(p)
	}
	return nil
}
