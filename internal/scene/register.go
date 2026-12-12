package scene

import (
	"fmt"
	"log"
	"os/exec"
	"runtime"
	"strconv"

	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{
			Name:           "scene",
			Target:         "HOST:PORT",
			OptionalTarget: true,
			Options:        []string{"style", "open", "wind", "water", "birds", "weather"},
			Help: "draws a forest in a web browser that follows the theme's inputs and shows its sounds, at " + DefaultAddr +
				" unless HOST:PORT says; style=pixel (the default), ink or lowpoly; open=false doesn't open a browser; wind, water, birds and weather each name the input that dial follows",
		},
		Open:  open,
		Check: check,
		Once:  true,
	})
}

// openBrowser reports whether the spec asks for a browser to be opened
// (open=true, the default).
func openBrowser(s output.Spec) (bool, error) {
	v, ok := s.Options["open"]
	if !ok {
		return true, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("--output %s: open=%s should be true or false", s, v)
	}
	return b, nil
}

func check(s output.Spec, env output.Env) error {
	if _, err := openBrowser(s); err != nil {
		return err
	}
	if _, err := Style(s.Options); err != nil {
		return fmt.Errorf("--output %s: %w", s, err)
	}
	if _, err := Bind(s.Options, env.Names.Inputs); err != nil {
		return fmt.Errorf("--output %s: %w", s, err)
	}
	return nil
}

func open(s output.Spec, env output.Env) (output.Output, error) {
	browse, err := openBrowser(s)
	if err != nil {
		return nil, err
	}
	addr := s.Target
	if addr == "" {
		addr = DefaultAddr
	}
	o, err := Listen(addr, s.Options, env.Names)
	if err != nil {
		return nil, fmt.Errorf("--output %s: %w", s, err)
	}
	log.Printf("scene: painting the %s forest at %s (%s)", o.StyleName(), o.URL(), describe(o.Binds()))
	if browse {
		go launch(o.URL())
	}
	return o, nil
}

// describe lists which input each dial follows, for the log.
func describe(binds map[string]string) string {
	s := ""
	for _, d := range Dials {
		if s != "" {
			s += ", "
		}
		if in, ok := binds[d]; ok {
			s += d + " follows " + in
		} else {
			s += d + " is a slider"
		}
	}
	return s
}

// launch opens url in the default browser. Failing to is no reason to
// stop: the address is in the log.
func launch(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("scene: couldn't open a browser (%v); open %s yourself", err, url)
		return
	}
	_ = cmd.Wait()
}
