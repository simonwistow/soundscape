package lights

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// Pixel is what one point of light should show: a colour, and how bright
// to show it (0 off .. 1 full).
type Pixel struct {
	Color      RGB
	Brightness float64
}

// Frame is the target for some of a driver's fixtures, by fixture name.
// Fixtures that haven't changed perceptibly since they were last sent are
// left out, so a frame is often partial.
type Frame struct {
	Time     time.Time
	Fixtures map[string][]Pixel
}

// Gamut is the range of colours a device can show.
type Gamut string

const (
	GamutSRGB  Gamut = "srgb"
	GamutHueC  Gamut = "hue-c" // Philips Hue colour lights since about 2016
	GamutWhite Gamut = "white" // brightness only (a white bulb, a plug)
)

// FixtureInfo is what the lights engine needs to know about a fixture.
type FixtureInfo struct {
	Name   string
	Pixels int
	Gamut  Gamut
	// MaxRate is the shortest time between updates the device should get.
	MaxRate time.Duration
	// NativeFade is whether the device fades to a new target itself, so
	// it can be sent targets far apart and still look smooth.
	NativeFade bool
}

// Driver puts frames on hardware (or a terminal). Apply must not block
// for long: the engine calls it from the soundscape's tick, so a driver
// that talks to a slow device keeps the latest frame and sends it at its
// own pace.
type Driver interface {
	Fixtures() []FixtureInfo
	Apply(ctx context.Context, f Frame) error
	Close() error
}

// FixtureSpec is one fixture in a lights config: a driver, and options
// that only that driver understands (a Hue light's name, a strip's
// host).
type FixtureSpec struct {
	Name          string
	Driver        string
	Options       map[string]string
	MaxBrightness float64 // 0 means 1
	// Pixels is how many segments the lights file draws the fixture in,
	// if it says: a driver that can show any number (the console, a
	// gradient) may show that many.
	Pixels int
}

// DriverFactory opens a driver for the fixtures a config gives it.
type DriverFactory func(fixtures []FixtureSpec) (Driver, error)

var drivers = map[string]DriverFactory{}

// Register makes a driver available to lights configs by name.
func Register(name string, f DriverFactory) {
	drivers[name] = f
}

// Drivers lists the available drivers' names.
func Drivers() []string {
	names := make([]string, 0, len(drivers))
	for n := range drivers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// openDrivers opens a driver for each driver the fixtures use, and
// returns which driver has each fixture.
func openDrivers(fixtures []FixtureSpec) ([]Driver, map[string]Driver, error) {
	byDriver := map[string][]FixtureSpec{}
	var order []string
	for _, f := range fixtures {
		if _, ok := byDriver[f.Driver]; !ok {
			order = append(order, f.Driver)
		}
		byDriver[f.Driver] = append(byDriver[f.Driver], f)
	}
	var opened []Driver
	owner := map[string]Driver{}
	fail := func(err error) ([]Driver, map[string]Driver, error) {
		for _, d := range opened {
			_ = d.Close()
		}
		return nil, nil, err
	}
	for _, name := range order {
		factory, ok := drivers[name]
		if !ok {
			return fail(fmt.Errorf("lights: no %q driver (have %v)", name, Drivers()))
		}
		d, err := factory(byDriver[name])
		if err != nil {
			return fail(fmt.Errorf("lights: %s: %w", name, err))
		}
		opened = append(opened, d)
		for _, info := range d.Fixtures() {
			owner[info.Name] = d
		}
		for _, f := range byDriver[name] {
			if owner[f.Name] == nil {
				return fail(fmt.Errorf("lights: %s driver didn't take fixture %q", name, f.Name))
			}
		}
	}
	return opened, owner, nil
}
