package lights

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"
)

func init() {
	Register("console", func(fixtures []FixtureSpec) (Driver, error) {
		return newConsole(consoleOut, fixtures), nil
	})
}

// consoleRate is the console's fastest update.
const consoleRate = 200 * time.Millisecond

// consoleOut is where the console driver writes; tests swap it.
var consoleOut io.Writer = os.Stdout

// console prints a line for each frame: every fixture it has, with a
// swatch of its colour, a bar for its brightness in that colour as the
// light would show it, and the numbers. It needs no hardware, so it's
// for trying a lights file out, and for an offline render.
type console struct {
	mu       sync.Mutex
	w        io.Writer
	fixtures []FixtureInfo
	shown    map[string]Pixel // the latest of every fixture, so each line shows all of them
}

func newConsole(w io.Writer, specs []FixtureSpec) *console {
	c := &console{w: w, shown: map[string]Pixel{}}
	for _, s := range specs {
		// Pulses would print a line every few milliseconds otherwise.
		c.fixtures = append(c.fixtures, FixtureInfo{Name: s.Name, Pixels: 1, Gamut: GamutSRGB, MaxRate: consoleRate})
	}
	return c
}

func (c *console) Fixtures() []FixtureInfo { return c.fixtures }

func (c *console) Apply(_ context.Context, f Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, px := range f.Fixtures {
		if len(px) > 0 {
			c.shown[name] = px[0]
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "lights %s", f.Time.Format("15:04:05"))
	for _, fi := range c.fixtures {
		px, ok := c.shown[fi.Name]
		if !ok {
			continue
		}
		_, changed := f.Fixtures[fi.Name]
		mark := " "
		if changed {
			mark = "*"
		}
		fmt.Fprintf(&b, "  %s%s %s %s %s %3.0f%%", mark, fi.Name, swatch(px.Color, "██"),
			px.Color.Hex(), brightnessBar(px), px.Brightness*100)
	}
	fmt.Fprintln(c.w, b.String())
	return nil
}

func (c *console) Close() error { return nil }

// swatch prints s in colour c, in 24-bit ANSI colour.
func swatch(c RGB, s string) string {
	r, g, b := c.Bytes()
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[0m", r, g, b, s)
}

// brightnessBar is ten cells, as many filled as the brightness, in the
// colour dimmed to that brightness.
func brightnessBar(px Pixel) string {
	const cells = 10
	n := int(math.Round(clamp01(px.Brightness) * cells))
	r, g, b := px.Color.Linear()
	k := clamp01(px.Brightness)
	dim := FromLinear(r*k, g*k, b*k)
	return "[" + swatch(dim, strings.Repeat("█", n)) + strings.Repeat("·", cells-n) + "]"
}
