package hue

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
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
	pending map[string]lights.Pixel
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
}

func openREST(ctx context.Context, c *Client, specs []lights.FixtureSpec) (*restDriver, error) {
	all, err := c.Lights(ctx)
	if err != nil {
		return nil, err
	}
	d := &restDriver{
		client:  c,
		targets: map[string]*restTarget{},
		pending: map[string]lights.Pixel{},
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
		errs:    map[string]time.Time{},
	}
	for _, s := range specs {
		name := s.Options["light"]
		if name == "" {
			return nil, fmt.Errorf("fixture %s: no light (a name or id; soundscape lights-list shows them)", s.Name)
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
		d.targets[s.Name] = &restTarget{light: l, gamut: l.Gamut(), interval: interval}
		d.fixtures = append(d.fixtures, lights.FixtureInfo{
			Name: s.Name, Pixels: 1, Gamut: gamut, MaxRate: interval, NativeFade: true,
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
			d.pending[name] = px[0]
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
		var px lights.Pixel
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
// interval.
func restCommand(px lights.Pixel, t *restTarget) map[string]any {
	fade := map[string]any{"duration": t.interval.Milliseconds()}
	if px.Brightness < 0.005 {
		return map[string]any{"on": map[string]any{"on": false}, "dynamics": fade}
	}
	pct := px.Brightness * 100
	if t.light.Dimming != nil {
		pct = math.Max(pct, t.light.Dimming.MinDimLevel)
	}
	cmd := map[string]any{
		"on":       map[string]any{"on": true},
		"dimming":  map[string]any{"brightness": math.Round(pct*100) / 100},
		"dynamics": fade,
	}
	if t.light.Color != nil {
		xy := ToXY(px.Color, t.gamut)
		cmd["color"] = map[string]any{"xy": map[string]any{"x": round4(xy.X), "y": round4(xy.Y)}}
	}
	return cmd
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
