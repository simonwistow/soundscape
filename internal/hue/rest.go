package hue

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/lights"
)

func init() {
	lights.Register("hue", func(specs []lights.FixtureSpec) (lights.Driver, error) {
		creds, err := LoadCredentials()
		if err != nil {
			return nil, err
		}
		c, err := NewClient(creds)
		if err != nil {
			return nil, err
		}
		return openREST(context.Background(), c, specs)
	})
}

const (
	// defaultInterval is how often a light gets a new target at most, and
	// how long it takes to fade to each: slow enough to leave the bridge
	// room (about ten light commands a second in all), and smooth because
	// the bulb fades itself.
	defaultInterval = 2 * time.Second
	// commandGap spaces commands to the bridge.
	commandGap = 100 * time.Millisecond
)

// restDriver sets lights with CLIP v2 commands from a goroutine of its
// own, so a slow bridge never holds up the soundscape. Each light keeps
// only its latest target: one that's superseded before it's sent is
// dropped.
type restDriver struct {
	client   *Client
	fixtures []lights.FixtureInfo
	targets  map[string]*restTarget // by fixture name

	mu      sync.Mutex
	pending map[string][]lights.Pixel
	wake    chan struct{}
	done    chan struct{}
	stopped chan struct{}

	// errs limits how often the same failure is logged.
	errs map[string]time.Time
}

type restTarget struct {
	light    Light
	gamut    Gamut
	interval time.Duration
	// gradient is the Hue gradient mode to show the pixels in, or "" to
	// send the light one colour.
	gradient string
}

// minGradientPoints is the fewest points a Hue gradient takes.
const minGradientPoints = 2

// gradientModes are the values of a fixture's gradient option, and the
// Hue mode each shows: blend fades from each pixel to the next, bands
// gives each pixel a stretch of its own.
var gradientModes = map[string]string{
	"true":  "interpolated_palette",
	"blend": "interpolated_palette",
	"bands": "segmented_palette",
}

func openREST(ctx context.Context, c *Client, specs []lights.FixtureSpec) (*restDriver, error) {
	all, err := c.Lights(ctx)
	if err != nil {
		return nil, err
	}
	d := &restDriver{
		client:  c,
		targets: map[string]*restTarget{},
		pending: map[string][]lights.Pixel{},
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
		errs:    map[string]time.Time{},
	}
	for _, s := range specs {
		name := s.Options["light"]
		if name == "" {
			return nil, fmt.Errorf("fixture %s: no light (a name or id; soundscape hue list shows them)", s.Name)
		}
		l, err := findLight(all, name)
		if err != nil {
			return nil, fmt.Errorf("fixture %s: %w", s.Name, err)
		}
		interval := defaultInterval
		if v, ok := s.Options["interval"]; ok {
			if interval, err = time.ParseDuration(v); err != nil || interval < commandGap {
				return nil, fmt.Errorf("fixture %s: interval %q should be a duration of at least %v, e.g. 2s", s.Name, v, commandGap)
			}
		}
		gamut := lights.GamutHueC
		if l.Color == nil {
			gamut = lights.GamutWhite
		}
		pixels := 1
		gradient := ""
		if v, ok := s.Options["gradient"]; ok && v != "false" {
			if gradient, ok = gradientModes[v]; !ok {
				return nil, fmt.Errorf("fixture %s: gradient %q should be blend, bands, true (blend) or false", s.Name, v)
			}
		}
		if gradient != "" {
			if l.Gradient == nil || l.Gradient.PointsCapable < minGradientPoints {
				return nil, fmt.Errorf("fixture %s: %q can't show a gradient", s.Name, l.Metadata.Name)
			}
			if m := l.Gradient.ModeValues; m != nil && !slices.Contains(m, gradient) {
				return nil, fmt.Errorf("fixture %s: %q can't show a gradient as %s", s.Name, l.Metadata.Name, s.Options["gradient"])
			}
			// As many points as the lights file draws, within what the
			// light takes.
			pixels = l.Gradient.PointsCapable
			if s.Pixels > 0 {
				pixels = min(max(s.Pixels, minGradientPoints), pixels)
			}
		}
		d.targets[s.Name] = &restTarget{light: l, gamut: l.Gamut(), interval: interval, gradient: gradient}
		d.fixtures = append(d.fixtures, lights.FixtureInfo{
			Name: s.Name, Pixels: pixels, Gamut: gamut, MaxRate: interval, NativeFade: true,
		})
	}
	go d.run()
	return d, nil
}

func (d *restDriver) Fixtures() []lights.FixtureInfo { return d.fixtures }

// Apply queues the frame's targets for the sender.
func (d *restDriver) Apply(_ context.Context, f lights.Frame) error {
	d.mu.Lock()
	for name, px := range f.Fixtures {
		if len(px) > 0 {
			d.pending[name] = px
		}
	}
	d.mu.Unlock()
	select {
	case d.wake <- struct{}{}:
	default:
	}
	return nil
}

func (d *restDriver) run() {
	defer close(d.stopped)
	for {
		select {
		case <-d.done:
			d.flush()
			return
		case <-d.wake:
			d.flush()
		}
	}
}

// flush sends every pending target, spaced out.
func (d *restDriver) flush() {
	for {
		d.mu.Lock()
		var name string
		var px []lights.Pixel
		for n, p := range d.pending {
			name, px = n, p
			break
		}
		if name != "" {
			delete(d.pending, name)
		}
		d.mu.Unlock()
		if name == "" {
			return
		}
		t := d.targets[name]
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := d.client.put(ctx, "light", t.light.ID, restCommand(px, t))
		cancel()
		if err != nil {
			d.logError(name, err)
			var se *StatusError
			if errors.As(err, &se) && se.Code == http.StatusTooManyRequests {
				time.Sleep(time.Second)
			}
		}
		time.Sleep(commandGap)
	}
}

func (d *restDriver) logError(fixture string, err error) {
	key := fixture + ": " + err.Error()
	if last, ok := d.errs[key]; ok && time.Since(last) < 30*time.Second {
		return
	}
	d.errs[key] = time.Now()
	log.Printf("lights: %s: %v", fixture, err)
}

// restCommand is the CLIP v2 light update for px, fading over the light's
// interval: one colour, or a gradient with a point for each pixel. A
// light has one brightness, so a gradient takes its brightest pixel's.
func restCommand(px []lights.Pixel, t *restTarget) map[string]any {
	fade := map[string]any{"duration": t.interval.Milliseconds()}
	bright := 0.0
	for _, p := range px {
		bright = math.Max(bright, p.Brightness)
	}
	if bright < 0.005 {
		return map[string]any{"on": map[string]any{"on": false}, "dynamics": fade}
	}
	pct := bright * 100
	if t.light.Dimming != nil {
		pct = math.Max(pct, t.light.Dimming.MinDimLevel)
	}
	cmd := map[string]any{
		"on":       map[string]any{"on": true},
		"dimming":  map[string]any{"brightness": math.Round(pct*100) / 100},
		"dynamics": fade,
	}
	switch {
	case t.light.Color == nil:
	case t.gradient != "" && len(px) >= minGradientPoints:
		points := make([]any, len(px))
		for i, p := range px {
			points[i] = map[string]any{"color": xyCommand(p, t.gamut)}
		}
		cmd["gradient"] = map[string]any{"points": points, "mode": t.gradient}
	default:
		cmd["color"] = xyCommand(px[0], t.gamut)
	}
	return cmd
}

func xyCommand(p lights.Pixel, g Gamut) map[string]any {
	xy := ToXY(p.Color, g)
	return map[string]any{"xy": map[string]any{"x": round4(xy.X), "y": round4(xy.Y)}}
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

// Close sends what's still pending, then stops. Lights keep their last
// colour.
func (d *restDriver) Close() error {
	select {
	case <-d.done:
	default:
		close(d.done)
	}
	select {
	case <-d.stopped:
	case <-time.After(5 * time.Second):
	}
	return nil
}
