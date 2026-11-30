package main

import (
	"fmt"
	"log"
	"maps"
	"slices"
	"strconv"
	"sync"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/lights"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/theme"
)

// lightChannels is what a theme and mapping offer a lights file to bind
// to: the theme's inputs and weather, every input the mapping provides
// (the theme's sounds needn't use them), and the theme's sounds.
func lightChannels(th theme.Theme, m mapping.Mapping) lights.Channels {
	ch := lights.Channels{Inputs: theme.Inputs(th), Sounds: map[string]string{}}
	for _, w := range th.Weather {
		ch.Inputs = append(ch.Inputs, w.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Inputs)) {
		if !slices.Contains(ch.Inputs, name) {
			ch.Inputs = append(ch.Inputs, name)
		}
	}
	for _, s := range th.Sounds {
		ch.Sounds[s.Name] = s.Input
	}
	return ch
}

// loadLights loads a lights file and checks it against the theme and
// mapping.
func loadLights(path string, th theme.Theme, m mapping.Mapping) (lights.Config, error) {
	cfg, err := lights.Load(assets.Disk{}, path)
	if err != nil {
		return lights.Config{}, err
	}
	if issues := cfg.Check(lightChannels(th, m)); len(issues) > 0 {
		return lights.Config{}, fmt.Errorf("%s: %w", path, joinErrors(issues))
	}
	return cfg, nil
}

// previewLights reports whether a lights output only previews on the
// console (preview=true).
func previewLights(spec output.Spec) (bool, error) {
	v, ok := spec.Options["preview"]
	if !ok {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("--output %s: preview=%s should be true or false", spec, v)
	}
	return b, nil
}

// lightsOutput is one --output lights, with its file, for hot reloads.
type lightsOutput struct {
	path   string
	lights *lights.Lights
}

func openLights(spec output.Spec, th theme.Theme, m mapping.Mapping) (lightsOutput, error) {
	preview, err := previewLights(spec)
	if err != nil {
		return lightsOutput{}, err
	}
	cfg, err := loadLights(spec.Target, th, m)
	if err != nil {
		return lightsOutput{}, err
	}
	l, err := lights.New(cfg, lights.Options{Preview: preview, Sounds: lightChannels(th, m).Sounds})
	if err != nil {
		return lightsOutput{}, fmt.Errorf("--output %s: %w", spec, err)
	}
	how := "driving"
	if preview {
		how = "previewing"
	}
	log.Printf("lights: %s %d fixture(s) from %s", how, len(cfg.Fixtures), spec.Target)
	return lightsOutput{path: spec.Target, lights: l}, nil
}

// lightsReloader reloads a lights file against whichever theme and
// mapping are current.
type lightsReloader struct {
	out lightsOutput

	mu      *sync.Mutex
	theme   *theme.Theme
	mapping *mapping.Mapping
}

func (r *lightsReloader) reload() error {
	r.mu.Lock()
	th, m := *r.theme, *r.mapping
	r.mu.Unlock()
	cfg, err := loadLights(r.out.path, th, m)
	if err != nil {
		return fmt.Errorf("%v\n(keeping previous lights)", err)
	}
	if err := r.out.lights.Reload(cfg); err != nil {
		return fmt.Errorf("%v (keeping previous lights)", err)
	}
	log.Printf("hot reload: %s: reloaded (%d bindings)", r.out.path, len(cfg.Bindings))
	return nil
}

func joinErrors(issues []error) error {
	if len(issues) == 1 {
		return issues[0]
	}
	msg := fmt.Sprintf("%d problems:", len(issues))
	for _, e := range issues {
		msg += "\n  - " + e.Error()
	}
	return fmt.Errorf("%s", msg)
}
