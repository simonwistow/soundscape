package main

import (
	"maps"
	"slices"

	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/theme"
)

// names is what a theme and mapping offer an output, such as lights, to
// bind to: the theme's inputs, weather and mood, every input the mapping
// provides (the theme's sounds needn't use them), and the theme's sounds.
func names(th theme.Theme, m mapping.Mapping) output.Names {
	n := output.Names{Inputs: theme.Inputs(th), Sounds: map[string]string{}}
	for _, w := range th.Weather {
		n.Inputs = append(n.Inputs, w.Name)
	}
	if th.Mood != nil {
		n.Inputs = append(n.Inputs, theme.MoodProvides...)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Inputs)) {
		if !slices.Contains(n.Inputs, name) {
			n.Inputs = append(n.Inputs, name)
		}
	}
	for _, s := range th.Sounds {
		n.Sounds[s.Name] = s.Input
	}
	return n
}
