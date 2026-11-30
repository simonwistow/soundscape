package hue

import (
	"math"

	"github.com/simonwistow/soundscape/internal/lights"
)

// Gamut is the triangle of CIE xy chromaticities a light can show.
type Gamut struct{ Red, Green, Blue XY }

// GamutC is most Hue colour lights' since about 2016.
var GamutC = Gamut{XY{0.6915, 0.3083}, XY{0.17, 0.7}, XY{0.1532, 0.0475}}

// whitePoint is D65, sRGB's white, for black (which has no chromaticity).
var whitePoint = XY{0.3127, 0.3290}

// ToXY converts an sRGB colour to the CIE xy chromaticity Hue lights
// take, brought inside the light's gamut. Brightness is separate.
func ToXY(c lights.RGB, g Gamut) XY {
	r, gr, b := c.Linear()
	X := 0.4124*r + 0.3576*gr + 0.1805*b
	Y := 0.2126*r + 0.7152*gr + 0.0722*b
	Z := 0.0193*r + 0.1192*gr + 0.9505*b
	sum := X + Y + Z
	if sum <= 0 {
		return whitePoint
	}
	return g.clamp(XY{X / sum, Y / sum})
}

// clamp returns p, or the nearest point of the gamut to it if it's outside.
func (g Gamut) clamp(p XY) XY {
	if g.contains(p) {
		return p
	}
	best, bestD := p, math.Inf(1)
	for _, e := range [][2]XY{{g.Red, g.Green}, {g.Green, g.Blue}, {g.Blue, g.Red}} {
		q := closestOnSegment(p, e[0], e[1])
		if d := math.Hypot(p.X-q.X, p.Y-q.Y); d < bestD {
			best, bestD = q, d
		}
	}
	return best
}

func (g Gamut) contains(p XY) bool {
	cross := func(a, b, c XY) float64 { return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X) }
	d1 := cross(g.Red, g.Green, p)
	d2 := cross(g.Green, g.Blue, p)
	d3 := cross(g.Blue, g.Red, p)
	neg := d1 < 0 || d2 < 0 || d3 < 0
	pos := d1 > 0 || d2 > 0 || d3 > 0
	return !(neg && pos)
}

func closestOnSegment(p, a, b XY) XY {
	dx, dy := b.X-a.X, b.Y-a.Y
	t := ((p.X-a.X)*dx + (p.Y-a.Y)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return XY{a.X + t*dx, a.Y + t*dy}
}
