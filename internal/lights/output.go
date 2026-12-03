package lights

import (
	"fmt"
	"log"
	"strconv"
	"sync"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{Name: "lights", Target: "PATH", Options: []string{"preview"}, Help: "drive coloured lights from the theme's inputs, as the lights file says (see LIGHTS.md); preview=true shows them on the console instead, with no hardware"},
		Open: openOutput,
		// Real lights keep pace with the world; a preview needn't.
		Offline: func(s output.Spec) bool {
			p, _ := preview(s)
			return p
		},
	})
}

// preview reports whether a lights output only previews on the console
// (preview=true).
func preview(s output.Spec) (bool, error) {
	v, ok := s.Options["preview"]
	if !ok {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("--output %s: preview=%s should be true or false", s, v)
	}
	return b, nil
}

// LoadChecked loads a lights file and checks it against what the theme
// and mapping offer.
func LoadChecked(path string, ch Channels) (Config, error) {
	cfg, err := Load(assets.Disk{}, path)
	if err != nil {
		return Config{}, err
	}
	if issues := cfg.Check(ch); len(issues) > 0 {
		return Config{}, fmt.Errorf("%s: %w", path, joinIssues(issues))
	}
	return cfg, nil
}

// fileOutput is one --output lights: Lights, with the file they come
// from, which it reloads when it changes.
type fileOutput struct {
	*Lights
	path string

	mu       sync.Mutex
	channels Channels // the current theme and mapping's
}

func openOutput(s output.Spec, env output.Env) (output.Output, error) {
	p, err := preview(s)
	if err != nil {
		return nil, err
	}
	cfg, err := LoadChecked(s.Target, env.Names)
	if err != nil {
		return nil, err
	}
	l, err := New(cfg, Options{Preview: p, Sounds: env.Names.Sounds, Clock: env.Clock})
	if err != nil {
		return nil, fmt.Errorf("--output %s: %w", s, err)
	}
	how := "driving"
	if p {
		how = "previewing"
	}
	log.Printf("lights: %s %d fixture(s) from %s", how, len(cfg.Fixtures), s.Target)
	return &fileOutput{Lights: l, path: s.Target, channels: env.Names}, nil
}

// Files is the lights file, to watch.
func (o *fileOutput) Files() []string { return []string{o.path} }

// Reload reloads the lights file, against the current theme and mapping.
func (o *fileOutput) Reload(string) error {
	o.mu.Lock()
	ch := o.channels
	o.mu.Unlock()
	cfg, err := LoadChecked(o.path, ch)
	if err != nil {
		return fmt.Errorf("%v\n(keeping previous lights)", err)
	}
	if err := o.Lights.Reload(cfg); err != nil {
		return fmt.Errorf("%v (keeping previous lights)", err)
	}
	log.Printf("hot reload: %s: reloaded (%d bindings)", o.path, len(cfg.Bindings))
	return nil
}

// Rebind follows a theme or mapping reload: it warns about bindings the
// new one leaves without a channel, and updates which input each sound
// follows.
func (o *fileOutput) Rebind(ch Channels) {
	o.mu.Lock()
	o.channels = ch
	o.mu.Unlock()
	if cfg, err := Load(assets.Disk{}, o.path); err == nil {
		for _, issue := range cfg.Check(ch) {
			log.Printf("warning: %s: %v (it'll read as 0)", o.path, issue)
		}
	}
	o.SetSounds(ch.Sounds)
}
