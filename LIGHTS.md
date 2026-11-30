# Lights

`--output lights:FILE` drives coloured lights from the same telemetry as the soundscape, so a lamp
can drift from green to red as errors creep in while the forest's storm builds. Give it alongside
the speakers (or any other output) to have both:

    soundscape --source fastly --output speakers --output lights:lights/study.yaml

Add `preview=true` to show the lights on the console instead, with no hardware:

    soundscape --source simulate --output lights:lights/study.yaml,preview=true

Each line shows every fixture's colour, its brightness as a bar in that colour, and the numbers; a
`*` marks the fixtures that changed. Lights run in real time, except a preview, which can render
as fast as the other offline outputs.

**Status:** the console is the only driver so far. Philips Hue (gradual colour changes), then Hue
pulses in time with sounds, WLED LED strips and an Elgato Stream Deck are planned (see `HUE.md`).

## The lights file

```yaml
fixtures:
  signe: { driver: hue, light: "Study Hue Lamp", max_brightness: 0.8 }

palettes:
  health:   # green -> red first, then brighter
    - { at: 0.0, color: "#2ecc40", brightness: 0.25 }
    - { at: 0.5, color: "#ff4136", brightness: 0.25 }
    - { at: 1.0, color: "#ff4136", brightness: 1.0 }

bindings:
  - { fixture: signe, input: trouble, palette: health, rise: 60s, fall: 5m }

quiet: { from: "23:00", to: "07:00", max_brightness: 0.1 }
```

### Fixtures

A fixture is a light, or part of one, by a name the bindings use. `driver` says what drives it,
and `max_brightness` (0 to 1) caps how bright it ever gets. Every other key is for the driver: a
Hue light's `light` name, say.

### Palettes

A palette is a list of stops, `at` from 0 to 1 in increasing order, each with a `color`
(`#rrggbb`) and a `brightness` (0 to 1). A value between two stops blends them. Colours blend in
OKLCH, a space where equal steps look equally different. So green to red passes through yellow and
orange, rather than the dim brown a straight RGB fade gives. Below the first stop, or above the
last, a value takes that stop's colour.

### Bindings

Each binding drives one fixture from a channel:

| key | |
|---|---|
| `fixture` | the fixture it drives |
| `input` | a theme input (`activity`, `flow`, `trouble`, `quirks`, ...), a theme's `weather`, or any other input the mapping provides |
| `sound` | instead of an input: the input a theme sound follows (`birds`, `river`, ...) |
| `palette` | the palette to colour it from |
| `color` | instead of a palette: one colour, at a brightness that follows the value |
| `rise`, `fall` | how slowly the light follows its value up and down, on top of the mapping's smoothing, e.g. `60s`, `5m` |
| `mode` | `ambient`, the default; `pulse`, which flashes with a sound's events, isn't supported yet |

`rise` and `fall` are time constants, as for weather's `build` and `clear`. The light gets about
two thirds of the way to a new value after one, and nearly all the way after three. A slow `fall`
lets errors creep in and take longer to clear. With neither, a light follows its value tick by
tick. Binding to a weather input such as the forest's `storm` gives a slow life for free.

### Quiet hours

`quiet` caps every fixture's brightness between `from` and `to`, local time (`23:00` to `07:00`
spans midnight), so a lamp doesn't blind anyone at 3am.

### Sending less

A light only gets an update when the change would be visible (about a just-noticeable colour
difference, or 1% brightness), and no faster than its driver allows. A steady input sends
nothing at all.

## Checking a lights file

`soundscape validate --lights FILE THEME` checks a lights file against a theme. Add `--source` or
`--mappings` to include the mapping's inputs as well as the theme's own:

    soundscape validate --source fastly --lights lights/study.yaml forest

A running soundscape checks it too, and reloads it when it changes, as it does themes and
mappings. A broken edit is reported, and the lights carry on as they were.

## Adding a driver

A driver (`internal/lights`) implements

```go
type Driver interface {
    Fixtures() []FixtureInfo
    Apply(ctx context.Context, f Frame) error
    Close() error
}
```

and registers itself with `lights.Register("name", factory)`. The engine eases each fixture
towards its target and hands drivers frames of the fixtures that changed, as colour and brightness
per pixel. `FixtureInfo` tells the engine a fixture's pixel count, gamut, fastest update rate and
whether it fades between colours itself. `Apply` mustn't block for long: a driver for a slow device
keeps the latest frame and sends it at its own pace.
