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
// light would show it, and the numbers; or, for a fixture in segments,
// each segment as it would show, first to last, and their brightnesses.
// It needs no hardware, so it's for trying a lights file out, and for an
// offline render.
type console struct {
	mu       sync.Mutex
	w        io.Writer
	fixtures []FixtureInfo
	shown    map[string][]Pixel // the latest of every fixture, so each line shows all of them
}

func newConsole(w io.Writer, specs []FixtureSpec) *console {
	c := &console{w: w, shown: map[string][]Pixel{}}
	for _, s := range specs {
		// Pulses would print a line every few milliseconds otherwise.
		c.fixtures = append(c.fixtures, FixtureInfo{Name: s.Name, Pixels: max(s.Pixels, 1), Gamut: GamutSRGB, MaxRate: consoleRate})
	}
	return c
}

func (c *console) Fixtures() []FixtureInfo { return c.fixtures }

func (c *console) Apply(_ context.Context, f Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, px := range f.Fixtures {
		if len(px) > 0 {
			c.shown[name] = px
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
		if len(px) == 1 {
			p := px[0]
			fmt.Fprintf(&b, "  %s%s %s %s %s %3.0f%%", mark, fi.Name, swatch(p.Color, "██"),
				p.Color.Hex(), brightnessBar(p), p.Brightness*100)
			continue
		}
		var cells, pct []string
		for _, p := range px {
			cells = append(cells, segment(p))
			pct = append(pct, fmt.Sprintf("%.0f%%", p.Brightness*100))
		}
		fmt.Fprintf(&b, "  %s%s [%s] %s", mark, fi.Name, strings.Join(cells, "|"), strings.Join(pct, " "))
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

// segment is one segment of a fixture as it would show: its colour dimmed
// to its brightness, or dots when it's off.
func segment(px Pixel) string {
	if px.Brightness < brightnessDeadband {
		return "··"
	}
	return swatch(dimmed(px), "██")
}

// dimmed is px's colour at its brightness.
func dimmed(px Pixel) RGB {
	r, g, b := px.Color.Linear()
	k := clamp01(px.Brightness)
	return FromLinear(r*k, g*k, b*k)
}

// brightnessBar is ten cells, as many filled as the brightness, in the
// colour dimmed to that brightness.
func brightnessBar(px Pixel) string {
	const cells = 10
	n := int(math.Round(clamp01(px.Brightness) * cells))
	return "[" + swatch(dimmed(px), strings.Repeat("█", n)) + strings.Repeat("·", cells-n) + "]"
}
