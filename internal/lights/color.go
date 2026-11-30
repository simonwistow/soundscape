package lights

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// RGB is a colour in sRGB, each channel 0..1 and gamma-encoded, as in a
// "#rrggbb" hex colour. It says nothing about brightness: a light shows
// it at whatever brightness its Pixel gives.
type RGB struct{ R, G, B float64 }

// ParseColor reads a "#rrggbb" (or "rrggbb") colour.
func ParseColor(s string) (RGB, error) {
	h := strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(h) != 6 {
		return RGB{}, fmt.Errorf("colour %q: want #rrggbb", s)
	}
	n, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return RGB{}, fmt.Errorf("colour %q: want #rrggbb", s)
	}
	return RGB{
		R: float64(n>>16&0xff) / 255,
		G: float64(n>>8&0xff) / 255,
		B: float64(n&0xff) / 255,
	}, nil
}

// Hex writes the colour as "#rrggbb".
func (c RGB) Hex() string {
	r, g, b := c.Bytes()
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

// Bytes returns the colour's channels as 0..255.
func (c RGB) Bytes() (r, g, b uint8) {
	to := func(v float64) uint8 { return uint8(math.Round(clamp01(v) * 255)) }
	return to(c.R), to(c.G), to(c.B)
}

// Linear returns the colour's channels with the sRGB gamma removed, in
// proportion to the light they stand for.
func (c RGB) Linear() (r, g, b float64) {
	return toLinear(c.R), toLinear(c.G), toLinear(c.B)
}

// FromLinear builds a colour from linear-light channels.
func FromLinear(r, g, b float64) RGB {
	return RGB{fromLinear(r), fromLinear(g), fromLinear(b)}
}

func toLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func fromLinear(v float64) float64 {
	if v <= 0.0031308 {
		return 12.92 * v
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

// lab is a colour in OKLab (Björn Ottosson, 2020): L is perceived
// lightness, a and b its green-red and blue-yellow axes. Equal distances
// in it look about equally different, which is what blending and
// deciding whether a change is visible both need.
type lab struct{ L, A, B float64 }

// lch is OKLab in polar form: lightness, chroma (colourfulness) and hue
// in radians.
type lch struct{ L, C, H float64 }

func (c RGB) lab() lab {
	r, g, b := c.Linear()
	return linearToLab(r, g, b)
}

func linearToLab(r, g, b float64) lab {
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return lab{
		L: 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		A: 1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		B: 0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

// linear converts back to linear sRGB, which may be out of gamut (a
// channel below 0 or above 1).
func (c lab) linear() (r, g, b float64) {
	l := c.L + 0.3963377774*c.A + 0.2158037573*c.B
	m := c.L - 0.1055613458*c.A - 0.0638541728*c.B
	s := c.L - 0.0894841775*c.A - 1.2914855480*c.B
	l, m, s = l*l*l, m*m*m, s*s*s
	return 4.0767416621*l - 3.3077115913*m + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*m - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*m + 1.7076147010*s
}

func (c lab) lch() lch {
	return lch{L: c.L, C: math.Hypot(c.A, c.B), H: math.Atan2(c.B, c.A)}
}

func (c lch) lab() lab {
	return lab{L: c.L, A: c.C * math.Cos(c.H), B: c.C * math.Sin(c.H)}
}

// distance is how different two colours look: about 0.02 is just
// noticeable side by side.
func distance(x, y RGB) float64 {
	a, b := x.lab(), y.lab()
	return math.Sqrt((a.L-b.L)*(a.L-b.L) + (a.A-b.A)*(a.A-b.A) + (a.B-b.B)*(a.B-b.B))
}

// Mix blends from x to y, t of the way (0..1), in OKLCH: lightness and
// colourfulness move evenly and the hue turns the short way round, so
// green to red passes through yellow and orange rather than the muddy
// brown a straight RGB fade gives. A colour the blend lands on that sRGB
// can't show is brought into gamut by giving up colourfulness, keeping its
// lightness and hue.
func Mix(x, y RGB, t float64) RGB {
	t = clamp01(t)
	a, b := x.lab().lch(), y.lab().lch()
	// A grey has no hue of its own, so it takes the other colour's.
	const grey = 1e-4
	if a.C < grey {
		a.H = b.H
	}
	if b.C < grey {
		b.H = a.H
	}
	dh := b.H - a.H
	for dh > math.Pi {
		dh -= 2 * math.Pi
	}
	for dh < -math.Pi {
		dh += 2 * math.Pi
	}
	m := lch{L: a.L + (b.L-a.L)*t, C: a.C + (b.C-a.C)*t, H: a.H + dh*t}
	return inGamut(m)
}

// inGamut returns c as sRGB, reducing its chroma until sRGB can show it.
func inGamut(c lch) RGB {
	fits := func(c lch) bool {
		r, g, b := c.lab().linear()
		const eps = 1e-6
		return r >= -eps && r <= 1+eps && g >= -eps && g <= 1+eps && b >= -eps && b <= 1+eps
	}
	if !fits(c) {
		lo, hi := 0.0, c.C
		for i := 0; i < 24; i++ {
			mid := (lo + hi) / 2
			if fits(lch{c.L, mid, c.H}) {
				lo = mid
			} else {
				hi = mid
			}
		}
		c.C = lo
	}
	r, g, b := c.lab().linear()
	return FromLinear(clamp01(r), clamp01(g), clamp01(b))
}

func clamp01(v float64) float64 {
	return math.Max(0, math.Min(1, v))
}
